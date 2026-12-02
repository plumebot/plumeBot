package sqlite

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"plumebot/internal/domain/entity"
)

func TestPluginScheduleCRUDAndQuota(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("打开测试数据库失败: %v", err)
	}
	defer s.Close()
	ctx := context.Background()

	// 0. 空表时 NextPluginScheduleFireAt 返回 false。
	if fireAt, ok, err := s.NextPluginScheduleFireAt(ctx); err != nil || ok || fireAt != 0 {
		t.Fatalf("空表 NextPluginScheduleFireAt 异常: fireAt=%d ok=%v err=%v", fireAt, ok, err)
	}

	// 1. 写入两条同群计划（每群上限 2，每插件上限 3）。
	for i := 1; i <= 2; i++ {
		err := s.UpsertPluginSchedule(ctx, entity.PluginSchedule{
			Plugin: "csstats", ID: fmt.Sprintf("team:%d", i),
			FireAt: int64(1000 + i*10), GroupID: "g1", UserID: "u1", CreatedAt: 900,
		}, 3, 2)
		if err != nil {
			t.Fatalf("Upsert 第 %d 条失败: %v", i, err)
		}
	}

	// 2. 同 (plugin, id) 在满配额下覆盖更新应成功（不占用新增配额）。
	if err := s.UpsertPluginSchedule(ctx, entity.PluginSchedule{
		Plugin: "csstats", ID: "team:1",
		FireAt: 1050, GroupID: "g1", UserID: "u1", CreatedAt: 950,
	}, 3, 2); err != nil {
		t.Fatalf("同 ID 覆盖应成功: %v", err)
	}

	// 3. 同群新增第 3 条应触发每群上限 ErrScheduleLimit。
	err = s.UpsertPluginSchedule(ctx, entity.PluginSchedule{
		Plugin: "csstats", ID: "team:3",
		FireAt: 1060, GroupID: "g1", UserID: "u1", CreatedAt: 960,
	}, 3, 2)
	if !errors.Is(err, entity.ErrScheduleLimit) {
		t.Fatalf("同群超限应返回 ErrScheduleLimit，实际 %v", err)
	}

	// 4. 换群 g2 插入第 3 条（插件总量=3）应成功；再插第 4 条触发每插件上限。
	if err := s.UpsertPluginSchedule(ctx, entity.PluginSchedule{
		Plugin: "csstats", ID: "team:3",
		FireAt: 1060, GroupID: "g2", UserID: "u2", CreatedAt: 960,
	}, 3, 2); err != nil {
		t.Fatalf("换群插入第 3 条应成功: %v", err)
	}
	err = s.UpsertPluginSchedule(ctx, entity.PluginSchedule{
		Plugin: "csstats", ID: "team:4",
		FireAt: 1070, GroupID: "g2", UserID: "u2", CreatedAt: 970,
	}, 3, 2)
	if !errors.Is(err, entity.ErrScheduleLimit) {
		t.Fatalf("插件超限应返回 ErrScheduleLimit，实际 %v", err)
	}

	// 5. ListDuePluginSchedules 按 fire_at 升序返回到期项，NextPluginScheduleFireAt 返回最早时间。
	if nextAt, ok, err := s.NextPluginScheduleFireAt(ctx); err != nil || !ok || nextAt != 1020 {
		t.Fatalf("NextPluginScheduleFireAt 应返回最早 1020: fireAt=%d ok=%v err=%v", nextAt, ok, err)
	}
	due, err := s.ListDuePluginSchedules(ctx, 1050)
	if err != nil {
		t.Fatalf("ListDuePluginSchedules 失败: %v", err)
	}
	if len(due) != 2 || due[0].ID != "team:2" || due[1].ID != "team:1" || due[1].FireAt != 1050 {
		t.Fatalf("到期列表不符合预期: %+v", due)
	}

	// 6. ClaimDuePluginSchedule 需 fire_at 匹配且原子删除。
	claimed, err := s.ClaimDuePluginSchedule(ctx, "csstats", "team:1", 1010)
	if err != nil || claimed {
		t.Fatalf("fire_at 不匹配不应认领: claimed=%v err=%v", claimed, err)
	}
	claimed, err = s.ClaimDuePluginSchedule(ctx, "csstats", "team:1", 1050)
	if err != nil || !claimed {
		t.Fatalf("fire_at 匹配应认领成功: claimed=%v err=%v", claimed, err)
	}
	claimedAgain, err := s.ClaimDuePluginSchedule(ctx, "csstats", "team:1", 1050)
	if err != nil || claimedAgain {
		t.Fatalf("重复认领应返回 false: claimed=%v err=%v", claimedAgain, err)
	}

	// 7. DeletePluginSchedule 幂等。
	if err := s.DeletePluginSchedule(ctx, "csstats", "nonexistent"); err != nil {
		t.Fatalf("删除不存在计划应幂等: %v", err)
	}
	if err := s.DeletePluginSchedule(ctx, "csstats", "team:2"); err != nil {
		t.Fatalf("删除 team:2 失败: %v", err)
	}

	// 8. 按插件清理不影响其他插件。
	if err := s.UpsertPluginSchedule(ctx, entity.PluginSchedule{
		Plugin: "other", ID: "x", FireAt: 2000, GroupID: "g1", UserID: "u1", CreatedAt: 100,
	}, 3, 2); err != nil {
		t.Fatal(err)
	}
	n, err := s.DeletePluginSchedulesByPlugin(ctx, "csstats")
	if err != nil || n != 1 {
		t.Fatalf("清理 csstats 应删 1 条，实际 %d (%v)", n, err)
	}
	rem, err := s.ListPluginSchedules(ctx)
	if err != nil || len(rem) != 1 || rem[0].Plugin != "other" {
		t.Fatalf("剩余计划应仅含 other: %+v (%v)", rem, err)
	}
	if err := s.DeletePluginSchedule(ctx, "other", "x"); err != nil {
		t.Fatal(err)
	}
	if fireAt, ok, err := s.NextPluginScheduleFireAt(ctx); err != nil || ok || fireAt != 0 {
		t.Fatalf("清空后 NextPluginScheduleFireAt 应返回 false: fireAt=%d ok=%v err=%v", fireAt, ok, err)
	}
}

func TestNextPluginScheduleFireAtQueryPlanUsesCoveringIndex(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("打开测试数据库失败: %v", err)
	}
	defer s.Close()

	plan := explainQueryPlanDetails(t, s.db, sqlNextPluginScheduleFireAt)
	if !strings.Contains(plan, "COVERING INDEX idx_plugin_schedules_fire_at") {
		t.Fatalf("sqlNextPluginScheduleFireAt 应命中覆盖索引 idx_plugin_schedules_fire_at，实际执行计划:\n%s", plan)
	}
}
