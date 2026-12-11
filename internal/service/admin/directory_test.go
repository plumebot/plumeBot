package admin

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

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
	// 验证 PrivateSessions 合并活跃私聊窗口。
	if len(all.PrivateSessions) == 0 || all.PrivateSessions[0].UserID != "u-priv" || all.PrivateSessions[0].DisplayName != "私聊昵称" {
		t.Fatalf("ListGroupSummaries PrivateSessions 应包含活跃私聊, 实际: %+v", all.PrivateSessions)
	}
}

type fakeDirectorySyncer struct {
	groupFn   func(ctx context.Context, groupID string) (string, error)
	privateFn func(ctx context.Context, userID string) (string, error)
	memberFn  func(ctx context.Context, groupID, userID string) (string, error)
}

func (f *fakeDirectorySyncer) SyncGroupName(ctx context.Context, groupID string) (string, error) {
	if f.groupFn != nil {
		return f.groupFn(ctx, groupID)
	}
	return "同步群名-" + groupID, nil
}

func (f *fakeDirectorySyncer) SyncPrivateName(ctx context.Context, userID string) (string, error) {
	if f.privateFn != nil {
		return f.privateFn(ctx, userID)
	}
	return "同步私聊-" + userID, nil
}

func (f *fakeDirectorySyncer) SyncMemberName(ctx context.Context, groupID, userID string) (string, error) {
	if f.memberFn != nil {
		return f.memberFn(ctx, groupID, userID)
	}
	return "同步成员-" + groupID + "-" + userID, nil
}

func TestSyncDirectoryNameAndRateLimits(t *testing.T) {
	store, err := sqlite.Open(t.TempDir())
	if err != nil {
		t.Fatalf("打开测试数据库失败: %v", err)
	}
	defer store.Close()

	now := time.Unix(1700000000, 0)
	syncer := &fakeDirectorySyncer{}
	svc := NewService(
		store,
		nil,
		nil,
		WithDirectorySyncer(syncer),
		WithDirectorySyncClock(func() time.Time { return now }),
	)
	ctx := context.Background()

	// 1. 手动更改群名后，同步成功应覆盖 name 并清空 remark。
	if _, err := svc.UpdateGroupRemark(ctx, "admin", "g1", "手动群名"); err != nil {
		t.Fatal(err)
	}
	res, err := svc.SyncDirectoryName(ctx, "admin", entity.DirectorySyncRequest{
		TargetType: entity.DirectoryTargetGroup,
		GroupID:    "g1",
	})
	if err != nil {
		t.Fatalf("SyncDirectoryName(group) 失败: %v", err)
	}
	if res.Name != "同步群名-g1" || res.Remark != "" {
		t.Fatalf("同步结果不符: %+v", res)
	}
	gm, err := store.GetChatGroupMeta(ctx, "g1")
	if err != nil || gm.Name != "同步群名-g1" || gm.Remark != "" {
		t.Fatalf("落库群名不符: %+v err=%v", gm, err)
	}

	// 2. 平台同步失败时，原有手动更改名应保留不变。
	if _, err := svc.UpdateMemberRemark(ctx, "admin", "", "u1", "手动私聊名"); err != nil {
		t.Fatal(err)
	}
	syncer.privateFn = func(context.Context, string) (string, error) {
		return "", entity.DirectorySyncErrorf("无权访问")
	}
	if _, err := svc.SyncDirectoryName(ctx, "admin", entity.DirectorySyncRequest{
		TargetType: entity.DirectoryTargetPrivate,
		UserID:     "u1",
	}); !errors.Is(err, entity.ErrDirectorySyncFailed) {
		t.Fatalf("平台失败应返回 ErrDirectorySyncFailed, 实际: %v", err)
	}
	pm, err := store.ListChatMemberMetas(ctx, "")
	if err != nil || pm["u1"].Remark != "手动私聊名" {
		t.Fatalf("同步失败后原有手动名称不应被覆盖: %+v err=%v", pm["u1"], err)
	}
	syncer.privateFn = nil

	// 3. 同目标 3 秒冷却。
	if _, err := svc.SyncDirectoryName(ctx, "admin", entity.DirectorySyncRequest{
		TargetType: entity.DirectoryTargetGroup,
		GroupID:    "g1",
	}); !errors.Is(err, entity.ErrRateLimited) {
		t.Fatalf("3 秒内重复同步同群应触发限流, 实际: %v", err)
	}
	now = now.Add(3 * time.Second)

	// 4. 群/成员同步共享 60 秒 30 次上限（此前 g1 已消耗 1 次，继续消耗 29 次后第 31 次应被拒绝）。
	for i := 0; i < 29; i++ {
		if _, err := svc.SyncDirectoryName(ctx, "admin", entity.DirectorySyncRequest{
			TargetType: entity.DirectoryTargetMember,
			GroupID:    "g1",
			UserID:     fmt.Sprintf("u-%d", i),
		}); err != nil {
			t.Fatalf("第 %d 次成员同步不应被限流: %v", i+2, err)
		}
	}
	if _, err := svc.SyncDirectoryName(ctx, "admin", entity.DirectorySyncRequest{
		TargetType: entity.DirectoryTargetGroup,
		GroupID:    "g-over",
	}); !errors.Is(err, entity.ErrRateLimited) {
		t.Fatalf("超过 30 QPM 应触发限流, 实际: %v", err)
	}
	now = now.Add(61 * time.Second)
	if _, err := svc.SyncDirectoryName(ctx, "admin", entity.DirectorySyncRequest{
		TargetType: entity.DirectoryTargetGroup,
		GroupID:    "g-over",
	}); err != nil {
		t.Fatalf("窗口过期后应恢复同步, 实际: %v", err)
	}

	// 5. 私聊 1 秒 10 次上限（此前 u1 在失败前消耗了 1 次）。
	now = now.Add(2 * time.Second)
	for i := 0; i < 10; i++ {
		if _, err := svc.SyncDirectoryName(ctx, "admin", entity.DirectorySyncRequest{
			TargetType: entity.DirectoryTargetPrivate,
			UserID:     fmt.Sprintf("p-%d", i),
		}); err != nil {
			t.Fatalf("第 %d 次私聊同步不应被限流: %v", i+1, err)
		}
	}
	if _, err := svc.SyncDirectoryName(ctx, "admin", entity.DirectorySyncRequest{
		TargetType: entity.DirectoryTargetPrivate,
		UserID:     "p-over",
	}); !errors.Is(err, entity.ErrRateLimited) {
		t.Fatalf("超过 10 QPS 应触发限流, 实际: %v", err)
	}
}
