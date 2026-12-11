package sqlite

import (
	"context"
	"errors"
	"testing"

	"plumebot/internal/domain/entity"
)

func TestMigrateChatDirectoryBackfillAndIdempotency(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(dir)
	if err != nil {
		t.Fatalf("打开测试数据库失败: %v", err)
	}
	ctx := context.Background()

	applied, err := s.appliedMigrations(ctx)
	if err != nil {
		t.Fatalf("读取迁移记录失败: %v", err)
	}
	if !applied["012_chat_directory.sql"] {
		t.Fatalf("012_chat_directory.sql 应已应用, 实际: %v", applied)
	}

	// 模拟存量业务表有数据、但 012 尚未执行的场景以验证回填 SQL。
	if err := s.UpsertGroupConfig(ctx, entity.GroupConfig{GroupID: "g-cfg", Mode: "auto"}); err != nil {
		t.Fatalf("写入 group_config 失败: %v", err)
	}
	if err := s.AddJargon(ctx, "g-jar", "热梗"); err != nil {
		t.Fatalf("写入 group_jargon 失败: %v", err)
	}
	if err := s.AddMemberFact(ctx, "g-mem", "u1", "事实1"); err != nil {
		t.Fatalf("写入群成员事实失败: %v", err)
	}
	if err := s.AddMemberFact(ctx, "", "u-priv", "私聊事实1"); err != nil {
		t.Fatalf("写入私聊成员事实失败: %v", err)
	}
	if err := s.UpsertBotState(ctx, entity.BotState{GroupID: "private:u-state", State: `{"energy":80}`}); err != nil {
		t.Fatalf("写入私聊运行态失败: %v", err)
	}

	for _, stmt := range []string{
		`DROP TABLE chat_groups`,
		`DROP TABLE chat_members`,
		`DELETE FROM schema_migrations WHERE version = '012_chat_directory.sql'`,
	} {
		if _, err := s.db.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("重置迁移环境失败 (%s): %v", stmt, err)
		}
	}
	s.Close()

	// 重新打开触发 012 迁移与回填。
	s2, err := Open(dir)
	if err != nil {
		t.Fatalf("重放 012 迁移失败: %v", err)
	}
	defer s2.Close()

	groupMetas, err := s2.ListChatGroupMetas(ctx)
	if err != nil {
		t.Fatalf("ListChatGroupMetas 失败: %v", err)
	}
	for _, wantGid := range []string{"g-cfg", "g-jar", "g-mem"} {
		if _, ok := groupMetas[wantGid]; !ok {
			t.Fatalf("回填应包含群 %s, 实际: %+v", wantGid, groupMetas)
		}
	}
	if _, ok := groupMetas["private:u-state"]; ok {
		t.Fatalf("private:* 不应写入 chat_groups: %+v", groupMetas)
	}

	privMembers, err := s2.ListChatMemberMetas(ctx, "")
	if err != nil {
		t.Fatalf("ListChatMemberMetas(私聊) 失败: %v", err)
	}
	if _, ok := privMembers["u-priv"]; !ok {
		t.Fatalf("回填应包含私聊成员 u-priv: %+v", privMembers)
	}
	if _, ok := privMembers["u-state"]; !ok {
		t.Fatalf("回填应包含私聊运行态成员 u-state: %+v", privMembers)
	}
	grpMembers, err := s2.ListChatMemberMetas(ctx, "g-mem")
	if err != nil {
		t.Fatalf("ListChatMemberMetas(g-mem) 失败: %v", err)
	}
	if _, ok := grpMembers["u1"]; !ok {
		t.Fatalf("回填应包含群成员 u1: %+v", grpMembers)
	}
}

func TestChatDirectoryMetaAndSummaries(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("打开测试数据库失败: %v", err)
	}
	defer s.Close()
	ctx := context.Background()

	// 群元信息：备注、群名保护（空名不覆盖已有群名，旧时间戳不倒退）。
	if _, err := s.UpdateChatGroupRemark(ctx, "g1", "开发群"); err != nil {
		t.Fatalf("UpdateChatGroupRemark 失败: %v", err)
	}
	if err := s.UpsertChatGroupMeta(ctx, "g1", "赛博摸鱼群", 200); err != nil {
		t.Fatalf("UpsertChatGroupMeta 失败: %v", err)
	}
	if err := s.UpsertChatGroupMeta(ctx, "g1", "", 100); err != nil {
		t.Fatalf("UpsertChatGroupMeta 空名更新失败: %v", err)
	}
	gm, err := s.ListChatGroupMetas(ctx)
	if err != nil {
		t.Fatalf("ListChatGroupMetas 失败: %v", err)
	}
	if gm["g1"].Name != "赛博摸鱼群" || gm["g1"].Remark != "开发群" || gm["g1"].LastActiveAt != 200 {
		t.Fatalf("群元信息保留语义不符: %+v", gm["g1"])
	}

	// 成员元信息与备注保护。
	if _, err := s.UpdateChatMemberRemark(ctx, "g1", "u1", "老王"); err != nil {
		t.Fatalf("UpdateChatMemberRemark 失败: %v", err)
	}
	if err := s.UpsertChatMemberMeta(ctx, "g1", "u1", "群名片A", 150); err != nil {
		t.Fatalf("UpsertChatMemberMeta 失败: %v", err)
	}
	if err := s.UpsertChatMemberMeta(ctx, "g1", "u1", "", 120); err != nil {
		t.Fatalf("UpsertChatMemberMeta 空昵称更新失败: %v", err)
	}
	mm, err := s.ListChatMemberMetas(ctx, "g1")
	if err != nil {
		t.Fatalf("ListChatMemberMetas 失败: %v", err)
	}
	if mm["u1"].DisplayName != "群名片A" || mm["u1"].Remark != "老王" || mm["u1"].LastActiveAt != 150 {
		t.Fatalf("成员元信息保留语义不符: %+v", mm["u1"])
	}

	// 构造多源摘要数据（g1 有全部字段；g2 无 group_config 但有黑话）。
	if err := s.UpsertGroupConfig(ctx, entity.GroupConfig{
		GroupID: "g1", Mode: "auto", EnergyMax: 80, GroupMgmtEnabled: 1,
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.UpsertGroupProfile(ctx, entity.GroupProfile{
		GroupID: "g1", Culture: "轻松写代码", Topics: []string{"Go", "SQLite", "Vue", "多余项"},
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.AddJargon(ctx, "g1", "炼丹"); err != nil {
		t.Fatal(err)
	}
	if err := s.AddJargon(ctx, "g2", "黑话1"); err != nil {
		t.Fatal(err)
	}
	if err := s.ConfirmJargon(ctx, "g2", "黑话1"); err != nil {
		t.Fatal(err)
	}
	if err := s.AddMemberFact(ctx, "g1", "u1", "喜欢喝美式"); err != nil {
		t.Fatal(err)
	}
	if err := s.AddMemberFact(ctx, "g1", "u1", "早睡失败常驻"); err != nil {
		t.Fatal(err)
	}
	if err := s.AddMemberFact(ctx, "", "u2", "私聊常问天气"); err != nil {
		t.Fatal(err)
	}
	if err := s.UpsertBotState(ctx, entity.BotState{GroupID: "g1", State: `{"energy":70}`}); err != nil {
		t.Fatal(err)
	}
	if err := s.UpsertBotState(ctx, entity.BotState{GroupID: "private:u2", State: `{"energy":60}`}); err != nil {
		t.Fatal(err)
	}
	if err := s.UpsertChatMemberMeta(ctx, "", "u2", "私聊小明", 300); err != nil {
		t.Fatal(err)
	}

	sumList, err := s.ListGroupSummaries(ctx)
	if err != nil {
		t.Fatalf("ListGroupSummaries 失败: %v", err)
	}
	if len(sumList.Items) != 2 || sumList.PrivateFactMemberCount != 1 || sumList.PrivateFactCount != 1 {
		t.Fatalf("群摘要汇总不符: %+v", sumList)
	}
	g1 := sumList.Items[0]
	if g1.GroupID != "g1" || !g1.Configured || !g1.HasProfile || !g1.HasBotState ||
		g1.JargonTotal != 1 || g1.JargonPending != 1 || g1.FactMemberCount != 1 || g1.FactCount != 2 ||
		len(g1.TopicsPreview) != 3 {
		t.Fatalf("g1 摘要不符: %+v", g1)
	}
	g2 := sumList.Items[1]
	if g2.GroupID != "g2" || g2.Configured || g2.JargonTotal != 1 || g2.JargonPending != 0 {
		t.Fatalf("g2 摘要不符: %+v", g2)
	}
	if len(sumList.PrivateStateSessions) != 1 || sumList.PrivateStateSessions[0].DisplayName != "私聊小明" {
		t.Fatalf("私聊运行态摘要不符: %+v", sumList.PrivateStateSessions)
	}

	members, err := s.ListFactMembers(ctx, "g1")
	if err != nil {
		t.Fatalf("ListFactMembers 失败: %v", err)
	}
	if len(members) != 1 || members[0].UserID != "u1" || members[0].FactCount != 2 ||
		members[0].FactPreview != "喜欢喝美式" || members[0].DisplayName != "群名片A" || members[0].Remark != "老王" {
		t.Fatalf("g1 成员摘要不符: %+v", members)
	}
}

func TestSyncChatNamesAndPrivateSessionsSummary(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("打开测试数据库失败: %v", err)
	}
	defer s.Close()
	ctx := context.Background()

	if _, err := s.GetChatGroupMeta(ctx, "missing"); !errors.Is(err, entity.ErrNotFound) {
		t.Fatalf("不存在的群应返回 ErrNotFound, 实际: %v", err)
	}

	// 手动设置群自定义名与活跃时间后，SyncChatGroupName 应覆盖 name 并清空 remark，同时保留 last_active_at。
	if err := s.UpsertChatGroupMeta(ctx, "g1", "旧群名", 500); err != nil {
		t.Fatal(err)
	}
	if _, err := s.UpdateChatGroupRemark(ctx, "g1", "手动群名"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SyncChatGroupName(ctx, "g1", ""); err == nil {
		t.Fatal("空群名同步应报错")
	}
	gm, err := s.SyncChatGroupName(ctx, "g1", "新群名")
	if err != nil {
		t.Fatalf("SyncChatGroupName 失败: %v", err)
	}
	if gm.Name != "新群名" || gm.Remark != "" || gm.LastActiveAt != 500 {
		t.Fatalf("SyncChatGroupName 未正确更新或清空 remark: %+v", gm)
	}

	// 成员与私聊同步应覆盖 display_name 并清空 remark，保留 last_active_at。
	if err := s.UpsertChatMemberMeta(ctx, "", "u-priv", "旧昵称", 600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.UpdateChatMemberRemark(ctx, "", "u-priv", "手动私聊名"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SyncChatMemberName(ctx, "", "u-priv", ""); err == nil {
		t.Fatal("空成员名同步应报错")
	}
	mm, err := s.SyncChatMemberName(ctx, "", "u-priv", "新昵称")
	if err != nil {
		t.Fatalf("SyncChatMemberName 失败: %v", err)
	}
	if mm.DisplayName != "新昵称" || mm.Remark != "" || mm.LastActiveAt != 600 {
		t.Fatalf("SyncChatMemberName 未正确更新或清空 remark: %+v", mm)
	}

	// 聚合私聊目录：chat_members / bot_state / member_facts / conversation_summary。
	if err := s.UpsertBotState(ctx, entity.BotState{GroupID: "private:u-priv", State: `{"energy":50}`}); err != nil {
		t.Fatal(err)
	}
	if err := s.AddMemberFact(ctx, "", "u-fact", "喜欢咖啡"); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveSummary(ctx, entity.Summary{ChatID: "private:u-sum", Seq: 1, Text: "摘要", CreatedAt: 100}); err != nil {
		t.Fatal(err)
	}

	sumList, err := s.ListGroupSummaries(ctx)
	if err != nil {
		t.Fatalf("ListGroupSummaries 失败: %v", err)
	}
	if len(sumList.PrivateSessions) != 3 {
		t.Fatalf("应聚合 3 个私聊会话, 实际: %+v", sumList.PrivateSessions)
	}
	byUID := make(map[string]entity.PrivateSessionSummary, len(sumList.PrivateSessions))
	for _, it := range sumList.PrivateSessions {
		byUID[it.UserID] = it
	}
	if got := byUID["u-priv"]; got.DisplayName != "新昵称" || !got.HasBotState || got.LastActiveAt != 600 {
		t.Fatalf("u-priv 私聊摘要不符: %+v", got)
	}
	if got := byUID["u-fact"]; got.SessionKey != "private:u-fact" || got.HasBotState {
		t.Fatalf("u-fact 私聊摘要不符: %+v", got)
	}
	if got := byUID["u-sum"]; got.SessionKey != "private:u-sum" || got.HasBotState {
		t.Fatalf("u-sum 私聊摘要不符: %+v", got)
	}
}
