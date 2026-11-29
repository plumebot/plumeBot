package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"testing"

	"plumebot/internal/domain/entity"
)

func TestMigrateAgentPlatform(t *testing.T) {
	ctx := context.Background()

	// 1. 新库建表并记录 007 迁移版本。
	freshDir := t.TempDir()
	s, err := Open(freshDir)
	if err != nil {
		t.Fatalf("打开新库失败: %v", err)
	}
	applied, err := s.appliedMigrations(ctx)
	if err != nil {
		s.Close()
		t.Fatalf("读取已执行迁移失败: %v", err)
	}
	if !applied["007_agent_platform.sql"] {
		s.Close()
		t.Fatalf("007_agent_platform.sql 应已执行, 实际: %v", applied)
	}
	if err := s.Close(); err != nil {
		t.Fatalf("关闭新库失败: %v", err)
	}

	// 2. 幂等重放：再次打开不报错。
	s2, err := Open(freshDir)
	if err != nil {
		t.Fatalf("重复打开应幂等: %v", err)
	}
	defer s2.Close()

	// 3. 验证数据库层默认值与非空 CHECK 约束：仅插入 agent 列时，platform 默认 'onebot'，updated_at 默认 0；
	//    空串或纯空白的 agent / platform 均被表级 CHECK 拦截。
	if _, err := s2.db.ExecContext(ctx, `INSERT INTO agent_platform (agent) VALUES ('DefaultCheck')`); err != nil {
		t.Fatalf("插入默认行失败: %v", err)
	}
	def, err := s2.GetAgentPlatform(ctx, "DefaultCheck")
	if err != nil {
		t.Fatalf("读取默认行失败: %v", err)
	}
	if def.Agent != "DefaultCheck" || def.Platform != entity.PlatformOneBot || def.ActivePlatform != "" || def.UpdatedAt != 0 {
		t.Fatalf("默认列值不符合预期: %+v", def)
	}
	if _, err := s2.db.ExecContext(ctx, `INSERT INTO agent_platform (agent) VALUES ('   ')`); err == nil {
		t.Fatal("空白 agent 应被表级 CHECK 约束拒绝")
	}
	if _, err := s2.db.ExecContext(ctx, `INSERT INTO agent_platform (agent, platform) VALUES ('BadPlatform', '  ')`); err == nil {
		t.Fatal("空白 platform 应被表级 CHECK 约束拒绝")
	}
	if _, err := s2.db.ExecContext(ctx, `INSERT INTO agent_platform (agent, active_platform) VALUES ('BadActive', '  ')`); err == nil {
		t.Fatal("纯空白 active_platform 应被表级 CHECK 约束拒绝")
	}

	// 4. 模拟 001～006 已应用的旧库，Open 后平滑增量执行 007。
	oldDir := t.TempDir()
	oldDBPath := filepath.Join(oldDir, "plumebot.db")
	db, err := sql.Open("sqlite", "file:"+oldDBPath+"?_busy_timeout=5000&_journal_mode=WAL")
	if err != nil {
		t.Fatalf("打开模拟旧库失败: %v", err)
	}
	if _, err := db.ExecContext(ctx, sqlCreateSchemaMigrations); err != nil {
		db.Close()
		t.Fatalf("创建 schema_migrations 失败: %v", err)
	}
	oldVersions := []string{
		"001_initial_schema.sql",
		"002_group_mgmt.sql",
		"003_admin_user.sql",
		"004_memory_recall.sql",
		"005_recall_chunks.sql",
		"006_plugin_schedules.sql",
	}
	for _, version := range oldVersions {
		source, err := schemaFS.ReadFile("migrations/" + version)
		if err != nil {
			db.Close()
			t.Fatalf("读取旧迁移 %s 失败: %v", version, err)
		}
		if _, err := db.ExecContext(ctx, string(source)); err != nil {
			db.Close()
			t.Fatalf("执行旧迁移 %s 失败: %v", version, err)
		}
		if _, err := db.ExecContext(ctx, `INSERT INTO schema_migrations (version) VALUES (?)`, version); err != nil {
			db.Close()
			t.Fatalf("记录旧迁移 %s 失败: %v", version, err)
		}
	}
	if err := db.Close(); err != nil {
		t.Fatalf("关闭模拟旧库失败: %v", err)
	}

	upgraded, err := Open(oldDir)
	if err != nil {
		t.Fatalf("旧库升级 Open 失败: %v", err)
	}
	defer upgraded.Close()

	upgradedApplied, err := upgraded.appliedMigrations(ctx)
	if err != nil {
		t.Fatalf("读取升级后迁移版本失败: %v", err)
	}
	if !upgradedApplied["007_agent_platform.sql"] {
		t.Fatalf("旧库升级后应记录 007_agent_platform.sql, 实际: %v", upgradedApplied)
	}
	if err := upgraded.UpsertAgentPlatform(ctx, entity.AgentPlatform{
		Agent:     "PlumeBot",
		Platform:  entity.PlatformQQBot,
		UpdatedAt: 1700000001,
	}); err != nil {
		t.Fatalf("升级后写入 agent_platform 失败: %v", err)
	}
}

func TestAgentPlatformCRUD(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(dir)
	if err != nil {
		t.Fatalf("打开测试数据库失败: %v", err)
	}
	closed := false
	t.Cleanup(func() {
		if !closed {
			_ = s.Close()
		}
	})
	ctx := context.Background()

	// 1. 未命中查询返回 ErrNotFound（含空串/纯空白），空库列表返回空切片。
	for _, missing := range []string{"PlumeBot", "", "   "} {
		if _, err := s.GetAgentPlatform(ctx, missing); !errors.Is(err, entity.ErrNotFound) {
			t.Fatalf("GetAgentPlatform(%q) 未绑定时应返回 ErrNotFound, 实际: %v", missing, err)
		}
	}
	emptyList, err := s.ListAgentPlatforms(ctx)
	if err != nil {
		t.Fatalf("空库 ListAgentPlatforms 失败: %v", err)
	}
	if len(emptyList) != 0 {
		t.Fatalf("空库应返回空切片, 实际: %+v", emptyList)
	}

	// 1.1 非法空值入参拒绝，且不污染存储。
	for _, invalid := range []entity.AgentPlatform{
		{Agent: "", Platform: entity.PlatformOneBot},
		{Agent: "   ", Platform: entity.PlatformOneBot},
		{Agent: "PlumeBot", Platform: ""},
		{Agent: "PlumeBot", Platform: "\t\n"},
	} {
		if err := s.UpsertAgentPlatform(ctx, invalid); err == nil {
			t.Fatalf("非法入参 %+v 应报错拒绝", invalid)
		}
	}

	// 2. 首次写入（含首尾空白自动裁剪）与精确读取。
	if err := s.UpsertAgentPlatform(ctx, entity.AgentPlatform{
		Agent:     "  PlumeBot  ",
		Platform:  "  " + entity.PlatformOneBot + "  ",
		UpdatedAt: 1700000100,
	}); err != nil {
		t.Fatalf("首次 UpsertAgentPlatform 失败: %v", err)
	}
	got, err := s.GetAgentPlatform(ctx, "PlumeBot")
	if err != nil {
		t.Fatalf("GetAgentPlatform 失败: %v", err)
	}
	if got.Agent != "PlumeBot" || got.Platform != entity.PlatformOneBot || got.UpdatedAt != 1700000100 {
		t.Fatalf("读取结果不符合预期: %+v", got)
	}
	// GetAgentPlatform 对带首尾空白的查询键对称裁剪命中同一记录。
	gotTrimmed, err := s.GetAgentPlatform(ctx, "  PlumeBot  ")
	if err != nil || gotTrimmed.Agent != "PlumeBot" || gotTrimmed.Platform != entity.PlatformOneBot {
		t.Fatalf("带空白键 GetAgentPlatform 应命中同一记录, 实际: %+v err=%v", gotTrimmed, err)
	}

	// 3. 同 agent 覆盖更新，不新增行；空 Platform 不会误覆盖已有记录。
	if err := s.UpsertAgentPlatform(ctx, entity.AgentPlatform{
		Agent:    "PlumeBot",
		Platform: "",
	}); err == nil {
		t.Fatal("空 Platform 覆盖写入应被拒绝")
	}
	if err := s.UpsertAgentPlatform(ctx, entity.AgentPlatform{
		Agent:     "PlumeBot",
		Platform:  entity.PlatformQQBot,
		UpdatedAt: 1700000200,
	}); err != nil {
		t.Fatalf("覆盖 UpsertAgentPlatform 失败: %v", err)
	}
	got, err = s.GetAgentPlatform(ctx, "PlumeBot")
	if err != nil {
		t.Fatalf("覆盖后 GetAgentPlatform 失败: %v", err)
	}
	if got.Platform != entity.PlatformQQBot || got.UpdatedAt != 1700000200 {
		t.Fatalf("覆盖更新结果不符合预期: %+v", got)
	}

	// 4. UpdatedAt <= 0 时自动填充当前 Unix 秒。
	if err := s.UpsertAgentPlatform(ctx, entity.AgentPlatform{
		Agent:    "AlphaBot",
		Platform: entity.PlatformOneBot,
	}); err != nil {
		t.Fatalf("自动时间戳 UpsertAgentPlatform 失败: %v", err)
	}
	alpha, err := s.GetAgentPlatform(ctx, "AlphaBot")
	if err != nil {
		t.Fatalf("读取 AlphaBot 失败: %v", err)
	}
	if alpha.UpdatedAt <= 0 {
		t.Fatalf("UpdatedAt 应自动填充正时间戳, 实际: %d", alpha.UpdatedAt)
	}

	// 5. 多 Agent 乱序写入，ListAgentPlatforms 按 agent 升序排列且互不干扰。
	if err := s.UpsertAgentPlatform(ctx, entity.AgentPlatform{
		Agent:     "ZetaBot",
		Platform:  entity.PlatformQQBot,
		UpdatedAt: 1700000300,
	}); err != nil {
		t.Fatalf("写入 ZetaBot 失败: %v", err)
	}
	list, err := s.ListAgentPlatforms(ctx)
	if err != nil {
		t.Fatalf("ListAgentPlatforms 失败: %v", err)
	}
	if len(list) != 3 ||
		list[0].Agent != "AlphaBot" || list[0].Platform != entity.PlatformOneBot ||
		list[1].Agent != "PlumeBot" || list[1].Platform != entity.PlatformQQBot || list[1].UpdatedAt != 1700000200 ||
		list[2].Agent != "ZetaBot" || list[2].Platform != entity.PlatformQQBot || list[2].UpdatedAt != 1700000300 {
		t.Fatalf("ListAgentPlatforms 排序或内容不符合预期: %+v", list)
	}

	// 6. 跨重启持久化验证。
	closed = true
	if err := s.Close(); err != nil {
		t.Fatalf("关闭数据库失败: %v", err)
	}
	reopened, err := Open(dir)
	if err != nil {
		t.Fatalf("重启 Open 失败: %v", err)
	}
	defer reopened.Close()

	reopenedList, err := reopened.ListAgentPlatforms(ctx)
	if err != nil {
		t.Fatalf("重启后 ListAgentPlatforms 失败: %v", err)
	}
	if len(reopenedList) != 3 || reopenedList[1].Agent != "PlumeBot" || reopenedList[1].Platform != entity.PlatformQQBot {
		t.Fatalf("重启后绑定记录丢失或变化: %+v", reopenedList)
	}
}

func TestDeleteAllPluginSchedules(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("打开测试数据库失败: %v", err)
	}
	defer s.Close()
	ctx := context.Background()

	// 1. 空表清理幂等返回 0。
	n, err := s.DeleteAllPluginSchedules(ctx)
	if err != nil || n != 0 {
		t.Fatalf("空表 DeleteAllPluginSchedules 应返回 (0, nil), 实际: (%d, %v)", n, err)
	}

	// 2. 写入跨插件、跨会话的多条待执行计划后一次性清空。
	for _, sch := range []entity.PluginSchedule{
		{Plugin: "remind", ID: "r1", FireAt: 2000, GroupID: "123456", UserID: "10001", CreatedAt: 1000},
		{Plugin: "csstats", ID: "c1", FireAt: 2100, GroupID: "80000000001", UserID: "80000000002", CreatedAt: 1000},
	} {
		if err := s.UpsertPluginSchedule(ctx, sch, 10, 10); err != nil {
			t.Fatalf("写入测试定时计划失败: %v", err)
		}
	}

	n, err = s.DeleteAllPluginSchedules(ctx)
	if err != nil || n != 2 {
		t.Fatalf("DeleteAllPluginSchedules 应清理 2 条记录, 实际: (%d, %v)", n, err)
	}
	rem, err := s.ListPluginSchedules(ctx)
	if err != nil || len(rem) != 0 {
		t.Fatalf("清理后 plugin_schedules 应为空, 实际: %+v (%v)", rem, err)
	}

	// 3. 再次调用保持幂等返回 0。
	n, err = s.DeleteAllPluginSchedules(ctx)
	if err != nil || n != 0 {
		t.Fatalf("重复 DeleteAllPluginSchedules 应返回 (0, nil), 实际: (%d, %v)", n, err)
	}
}

func TestSwitchAndActivateAgentPlatformClosesLiveWindow(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("打开测试数据库失败: %v", err)
	}
	defer s.Close()
	ctx := context.Background()

	// 1. 首次启动激活 qqbot：seed 记录并记录 active_platform=qqbot。
	seeded, cleared, err := s.ActivateAgentPlatform(ctx, "PlumeBot", entity.PlatformQQBot)
	if err != nil || !seeded || cleared != 0 {
		t.Fatalf("首次激活 qqbot 异常: seeded=%v cleared=%d err=%v", seeded, cleared, err)
	}

	// 2. qqbot 运行期间产生定时计划，管理员执行 SwitchAgentPlatform(onebot)：
	//    立即清理当前计划，目标 platform=onebot，但保留 active_platform=qqbot 待重启核销。
	if err := s.UpsertPluginSchedule(ctx, entity.PluginSchedule{
		Plugin: "remind", ID: "qq-before-bind", FireAt: 2000, GroupID: "80000000001", UserID: "80000000002", CreatedAt: 1000,
	}, 10, 10); err != nil {
		t.Fatal(err)
	}
	sw, err := s.SwitchAgentPlatform(ctx, "PlumeBot", entity.PlatformOneBot)
	if err != nil {
		t.Fatalf("SwitchAgentPlatform 失败: %v", err)
	}
	if !sw.Changed || sw.PrevPlatform != entity.PlatformQQBot || sw.ClearedSchedules != 1 {
		t.Fatalf("切换结果不符合预期: %+v", sw)
	}
	mid, err := s.GetAgentPlatform(ctx, "PlumeBot")
	if err != nil || mid.Platform != entity.PlatformOneBot || mid.ActivePlatform != entity.PlatformQQBot {
		t.Fatalf("重启前应保持 active_platform=qqbot, 实际: %+v err=%v", mid, err)
	}
	bindUpdatedAt := mid.UpdatedAt

	// 3. 模拟 TOCTOU 竞态窗口：旧 qqbot 进程在退出前又写入一条 800 号段定时计划。
	if err := s.UpsertPluginSchedule(ctx, entity.PluginSchedule{
		Plugin: "remind", ID: "qq-straggler", FireAt: 2100, GroupID: "80000000001", UserID: "80000000002", CreatedAt: 1001,
	}, 10, 10); err != nil {
		t.Fatal(err)
	}

	// 4. 新进程按 onebot 启动并执行 ActivateAgentPlatform：识别 active_platform(qqbot) != onebot，
	//    自动兜底清空窗口期残留的 800 号段计划，推进 active_platform=onebot 且保留绑定 updated_at。
	seeded, cleared, err = s.ActivateAgentPlatform(ctx, "PlumeBot", entity.PlatformOneBot)
	if err != nil || seeded || cleared != 1 {
		t.Fatalf("重启激活应兜底清理 1 条窗口期残留计划: seeded=%v cleared=%d err=%v", seeded, cleared, err)
	}
	rem, err := s.ListPluginSchedules(ctx)
	if err != nil || len(rem) != 0 {
		t.Fatalf("兜底清理后 plugin_schedules 应为空, 实际: %+v err=%v", rem, err)
	}
	after, err := s.GetAgentPlatform(ctx, "PlumeBot")
	if err != nil || after.Platform != entity.PlatformOneBot || after.ActivePlatform != entity.PlatformOneBot || after.UpdatedAt != bindUpdatedAt {
		t.Fatalf("重启激活后记录不符合预期: %+v (期望 updated_at=%d) err=%v", after, bindUpdatedAt, err)
	}

	// 5. 常规同平台重启：不清理 onebot 新建的定时计划，也不改写 updated_at。
	if err := s.UpsertPluginSchedule(ctx, entity.PluginSchedule{
		Plugin: "remind", ID: "ob-keep", FireAt: 2200, GroupID: "123456", UserID: "10001", CreatedAt: 1002,
	}, 10, 10); err != nil {
		t.Fatal(err)
	}
	seeded, cleared, err = s.ActivateAgentPlatform(ctx, "PlumeBot", entity.PlatformOneBot)
	if err != nil || seeded || cleared != 0 {
		t.Fatalf("常规同平台重启不应清理计划: seeded=%v cleared=%d err=%v", seeded, cleared, err)
	}
	rem, _ = s.ListPluginSchedules(ctx)
	if len(rem) != 1 || rem[0].ID != "ob-keep" {
		t.Fatalf("常规同平台重启应保留既有计划: %+v", rem)
	}
}

func TestSwitchAgentPlatformMultiAgentPreservesActiveSchedules(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("打开测试数据库失败: %v", err)
	}
	defer s.Close()
	ctx := context.Background()

	if err := s.CreateAgent(ctx, entity.AgentProfile{
		Name:     "Alpha",
		IsActive: true,
		Platform: entity.PlatformOneBot,
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.CreateAgent(ctx, entity.AgentProfile{
		Name:     "Beta",
		IsActive: false,
		Platform: entity.PlatformOneBot,
	}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.ActivateAgentPlatform(ctx, "Alpha", entity.PlatformOneBot); err != nil {
		t.Fatal(err)
	}
	if err := s.UpsertPluginSchedule(ctx, entity.PluginSchedule{
		Plugin: "remind", ID: "alpha-job", FireAt: 3000, GroupID: "123456", UserID: "10001", CreatedAt: 1000,
	}, 10, 10); err != nil {
		t.Fatal(err)
	}

	// 修改非活跃 Agent Beta 的平台：不应清理当前活跃 Alpha 的定时计划。
	swInactive, err := s.SwitchAgentPlatform(ctx, "Beta", entity.PlatformQQBot)
	if err != nil {
		t.Fatalf("SwitchAgentPlatform(Beta) 失败: %v", err)
	}
	if !swInactive.Changed || swInactive.ClearedSchedules != 0 || swInactive.Binding.Platform != entity.PlatformQQBot {
		t.Fatalf("切换非活跃 Agent 平台不应清理定时计划, 实际 %+v", swInactive)
	}
	rem, err := s.ListPluginSchedules(ctx)
	if err != nil || len(rem) != 1 || rem[0].ID != "alpha-job" {
		t.Fatalf("活跃 Agent 定时计划应完好保留, 实际 %+v err=%v", rem, err)
	}

	// 修改活跃 Agent Alpha 的平台：应清理 1 条定时计划。
	swActive, err := s.SwitchAgentPlatform(ctx, "Alpha", entity.PlatformQQBot)
	if err != nil {
		t.Fatalf("SwitchAgentPlatform(Alpha) 失败: %v", err)
	}
	if !swActive.Changed || swActive.ClearedSchedules != 1 {
		t.Fatalf("切换活跃 Agent 平台应清理 1 条计划, 实际 %+v", swActive)
	}
	rem, _ = s.ListPluginSchedules(ctx)
	if len(rem) != 0 {
		t.Fatalf("活跃 Agent 跨平台后计划应清空, 实际 %+v", rem)
	}
}
