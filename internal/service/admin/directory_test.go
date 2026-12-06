package admin

import (
	"context"
	"strings"
	"testing"

	"plumebot/internal/domain/entity"
	"plumebot/internal/infra/sqlite"
)

func TestDirectorySummariesFilteringAndWindowMerge(t *testing.T) {
	store, err := sqlite.Open(t.TempDir())
	if err != nil {
		t.Fatalf("打开测试数据库失败: %v", err)
	}
	defer store.Close()

	mem := newFakeSessionMem()
	mem.sessions["g-mem-only"] = []entity.Message{
		textMsg("g-mem-only", "u1", "阿花", "大家好"),
	}
	mem.sessions["g-mem-only"][0].Timestamp = 500
	mem.sessions["g1"] = []entity.Message{
		textMsg("g1", "u2", "窗口昵称", "晚安"),
	}
	mem.sessions["g1"][0].Timestamp = 400
	mem.sessions["private:u-priv"] = []entity.Message{
		{
			UserID:      "u-priv",
			SenderName:  "私聊昵称",
			MessageType: "private",
			Timestamp:   450,
			Parts:       []entity.ContentPart{{Type: entity.PartTypeText, Text: "hi"}},
		},
	}

	svc := &Service{store: store, mem: mem, win: mem, sum: mem}
	ctx := context.Background()

	if _, err := svc.UpsertGroupConfig(ctx, "admin", entity.GroupConfig{GroupID: "g1", Mode: "auto", GroupMgmtEnabled: 1}); err != nil {
		t.Fatal(err)
	}
	if err := store.AddJargon(ctx, "g1", "待审词"); err != nil {
		t.Fatal(err)
	}
	if err := svc.AddMemberFact(ctx, "admin", "g1", "u2", "夜猫子"); err != nil {
		t.Fatal(err)
	}
	if err := svc.AddMemberFact(ctx, "admin", "", "u-priv", "喜欢猫"); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.UpdateGroupRemark(ctx, "admin", "g1", "主力交流群"); err != nil {
		t.Fatal(err)
	}

	// 验证内存活跃群合并 + 按活跃时间倒序。
	all, err := svc.ListGroupSummaries(ctx, "", "all")
	if err != nil {
		t.Fatalf("ListGroupSummaries(all) 失败: %v", err)
	}
	if all.Total != 2 || all.Items[0].GroupID != "g-mem-only" || all.Items[1].GroupID != "g1" {
		t.Fatalf("群摘要合并/排序不符: %+v", all)
	}

	// scope + query 过滤。
	pend, err := svc.ListGroupSummaries(ctx, "主力", "pending")
	if err != nil || pend.Total != 1 || pend.Items[0].GroupID != "g1" {
		t.Fatalf("pending+关键词过滤不符: %v %+v", err, pend)
	}
	unconf, err := svc.ListGroupSummaries(ctx, "", "unconfigured")
	if err != nil || unconf.Total != 1 || unconf.Items[0].GroupID != "g-mem-only" {
		t.Fatalf("unconfigured 过滤不符: %v %+v", err, unconf)
	}
	if _, err := svc.ListGroupSummaries(ctx, "", "unknown-scope"); !isValidation(err) {
		t.Fatalf("非法 scope 应返回 ValidationError, 实际: %v", err)
	}

	// 成员摘要：内存窗口兜底补齐 DisplayName（群聊 + 私聊）。
	grpMems, err := svc.ListFactMembers(ctx, "g1", "窗口昵称")
	if err != nil || len(grpMems) != 1 || grpMems[0].DisplayName != "窗口昵称" {
		t.Fatalf("群成员窗口昵称补全/过滤不符: %v %+v", err, grpMems)
	}
	privMems, err := svc.ListFactMembers(ctx, "", "")
	if err != nil || len(privMems) != 1 || privMems[0].DisplayName != "私聊昵称" {
		t.Fatalf("私聊成员窗口昵称补全不符: %v %+v", err, privMems)
	}

	// 备注校验。
	if _, err := svc.UpdateGroupRemark(ctx, "admin", "", "备注"); !isValidation(err) {
		t.Fatalf("空 group_id 应校验失败, 实际: %v", err)
	}
	if _, err := svc.UpdateGroupRemark(ctx, "admin", "g1", strings.Repeat("a", maxRemarkLen+1)); !isValidation(err) {
		t.Fatalf("超长备注应校验失败, 实际: %v", err)
	}
	if _, err := svc.UpdateMemberRemark(ctx, "admin", "", "", "备注"); !isValidation(err) {
		t.Fatalf("空 user_id 应校验失败, 实际: %v", err)
	}

	// ListSessions 补齐 remark 与 display_name。
	ovs := svc.ListSessions(ctx)
	byKey := make(map[string]entity.SessionOverview, len(ovs))
	for _, o := range ovs {
		byKey[o.Key] = o
	}
	if byKey["g1"].Remark != "主力交流群" {
		t.Fatalf("ListSessions g1 应带备注, 实际: %+v", byKey["g1"])
	}
	if byKey["private:u-priv"].DisplayName != "私聊昵称" {
		t.Fatalf("ListSessions 私聊应带窗口昵称兜底, 实际: %+v", byKey["private:u-priv"])
	}
}
