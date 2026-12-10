package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"testing"

	"plumebot/internal/domain/entity"
)

func TestMigratePlatformConfigs(t *testing.T) {
	ctx := context.Background()

	// 1. 新库建表并记录 008 迁移版本。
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
	if !applied["008_platform_configs.sql"] {
		s.Close()
		t.Fatalf("008_platform_configs.sql 应已执行, 实际: %v", applied)
	}
	if err := s.Close(); err != nil {
		t.Fatalf("关闭新库失败: %v", err)
	}

	// 2. 幂等重放与表级 CHECK 约束。
	s2, err := Open(freshDir)
	if err != nil {
		t.Fatalf("重复打开应幂等: %v", err)
	}
	defer s2.Close()

	if _, err := s2.db.ExecContext(ctx, `INSERT INTO platform_configs (platform) VALUES ('')`); err == nil {
		t.Fatal("空 platform 应被表级 CHECK 约束拒绝")
	}
	if _, err := s2.db.ExecContext(ctx, `INSERT INTO platform_configs (platform) VALUES ('   ')`); err == nil {
		t.Fatal("纯空白 platform 应被表级 CHECK 约束拒绝")
	}

	// 3. 模拟 001～007 已应用的旧库，Open 后平滑增量执行 008。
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
		"007_agent_platform.sql",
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
	if !upgradedApplied["008_platform_configs.sql"] {
		t.Fatalf("旧库升级后应记录 008_platform_configs.sql, 实际: %v", upgradedApplied)
	}
}

func TestPlatformConfigsCRUDAndSeed(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("打开测试数据库失败: %v", err)
	}
	defer s.Close()
	ctx := context.Background()

	// 1. 空库查询返回 ErrNotFound，List 返回非 nil 空切片。
	for _, missing := range []string{entity.PlatformOneBot, entity.PlatformQQBot, "", "   "} {
		if _, err := s.GetPlatformConfig(ctx, missing); !errors.Is(err, entity.ErrNotFound) {
			t.Fatalf("GetPlatformConfig(%q) 应返回 ErrNotFound, 实际: %v", missing, err)
		}
	}
	empty, err := s.ListPlatformConfigs(ctx)
	if err != nil || empty == nil || len(empty) != 0 {
		t.Fatalf("空库 ListPlatformConfigs 应返回非 nil 空切片, 实际: %#v err=%v", empty, err)
	}

	// 2. 非法平台入参拒绝。
	if err := s.UpsertPlatformConfig(ctx, entity.PlatformConfig{Platform: ""}); err == nil {
		t.Fatal("空 platform 应报错拒绝")
	}
	if err := s.UpsertPlatformConfig(ctx, entity.PlatformConfig{Platform: "wechat"}); err == nil {
		t.Fatal("未知 platform 应报错拒绝")
	}
	if _, err := s.SeedPlatformConfigIfNotExists(ctx, entity.PlatformConfig{Platform: "  "}); err == nil {
		t.Fatal("Seed 空 platform 应报错拒绝")
	}

	// 3. SeedPlatformConfigIfNotExists：首次写入成功（seeded=true），二次调用不覆盖既有记录（seeded=false）。
	seeded, err := s.SeedPlatformConfigIfNotExists(ctx, entity.PlatformConfig{
		Platform: " " + entity.PlatformOneBot + " ",
		OneBot: entity.OneBotPlatformConfig{
			SelfID:      "10001",
			WsURL:       "ws://127.0.0.1:3001",
			AccessToken: "seed-token",
		},
		UpdatedAt: 1700000100,
	})
	if err != nil || !seeded {
		t.Fatalf("首次 Seed 应成功返回 seeded=true, 实际: seeded=%v err=%v", seeded, err)
	}

	seededAgain, err := s.SeedPlatformConfigIfNotExists(ctx, entity.PlatformConfig{
		Platform: entity.PlatformOneBot,
		OneBot: entity.OneBotPlatformConfig{
			SelfID:      "99999",
			WsURL:       "ws://127.0.0.1:4000",
			AccessToken: "overwrite-token",
		},
		UpdatedAt: 1700000999,
	})
	if err != nil || seededAgain {
		t.Fatalf("重复 Seed 应跳过并返回 seeded=false, 实际: seeded=%v err=%v", seededAgain, err)
	}

	gotOB, err := s.GetPlatformConfig(ctx, " "+entity.PlatformOneBot+" ")
	if err != nil {
		t.Fatalf("GetPlatformConfig(onebot) 失败: %v", err)
	}
	if gotOB.OneBot.SelfID != "10001" || gotOB.OneBot.WsURL != "ws://127.0.0.1:3001" || gotOB.OneBot.AccessToken != "seed-token" || gotOB.UpdatedAt != 1700000100 {
		t.Fatalf("Seed 记录被意外修改: %+v", gotOB)
	}

	// 4. UpsertPlatformConfig 更新覆盖 + qqbot 往返 + 自动时间戳 + ListPlatformConfigs 按 platform 升序。
	if err := s.UpsertPlatformConfig(ctx, entity.PlatformConfig{
		Platform: entity.PlatformQQBot,
		QQBot: entity.QQBotPlatformConfig{
			AppID:        "10203040",
			ClientSecret: "sec-qq-123",
			Sandbox:      true,
		},
	}); err != nil {
		t.Fatalf("Upsert qqbot 失败: %v", err)
	}
	gotQB, err := s.GetPlatformConfig(ctx, entity.PlatformQQBot)
	if err != nil {
		t.Fatalf("GetPlatformConfig(qqbot) 失败: %v", err)
	}
	if gotQB.QQBot.AppID != "10203040" || gotQB.QQBot.ClientSecret != "sec-qq-123" || !gotQB.QQBot.Sandbox || gotQB.UpdatedAt <= 0 {
		t.Fatalf("qqbot 配置往返不符: %+v", gotQB)
	}

	list, err := s.ListPlatformConfigs(ctx)
	if err != nil {
		t.Fatalf("ListPlatformConfigs 失败: %v", err)
	}
	if len(list) != 2 || list[0].Platform != entity.PlatformOneBot || list[1].Platform != entity.PlatformQQBot {
		t.Fatalf("ListPlatformConfigs 排序或内容不符: %+v", list)
	}
}

func TestMultiPlatformConfigsMigrationAndRefGuard(t *testing.T) {
	ctx := context.Background()

	// 1. 模拟 001～012 旧库，插入旧 platform_configs 与 agent_platform 记录，升级到 013。
	oldDir := t.TempDir()
	oldDBPath := filepath.Join(oldDir, "plumebot.db")
	db, err := sql.Open("sqlite", "file:"+oldDBPath+"?_busy_timeout=5000&_journal_mode=WAL")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, sqlCreateSchemaMigrations); err != nil {
		db.Close()
		t.Fatal(err)
	}
	oldVersions := []string{
		"001_initial_schema.sql", "002_group_mgmt.sql", "003_admin_user.sql", "004_memory_recall.sql",
		"005_recall_chunks.sql", "006_plugin_schedules.sql", "007_agent_platform.sql", "008_platform_configs.sql",
		"009_agents_and_llm.sql", "010_summary_fused.sql", "011_recall_perf_and_gc.sql", "012_chat_directory.sql",
	}
	for _, v := range oldVersions {
		script, err := schemaFS.ReadFile("migrations/" + v)
		if err != nil {
			db.Close()
			t.Fatal(err)
		}
		if _, err := db.ExecContext(ctx, string(script)); err != nil {
			db.Close()
			t.Fatal(err)
		}
		if _, err := db.ExecContext(ctx, `INSERT INTO schema_migrations (version) VALUES (?)`, v); err != nil {
			db.Close()
			t.Fatal(err)
		}
	}
	if _, err := db.ExecContext(ctx,
		`INSERT INTO platform_configs (platform, config_json, updated_at) VALUES ('qqbot', '{"app_id":"old-app","client_secret":"old-sec","sandbox":true}', 1700000100)`,
	); err != nil {
		db.Close()
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx,
		`INSERT INTO agent_platform (agent, platform, active_platform, updated_at) VALUES ('PlumeBot', 'qqbot', 'qqbot', 1700000100)`,
	); err != nil {
		db.Close()
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	s, err := Open(oldDir)
	if err != nil {
		t.Fatalf("旧库升级 013 失败: %v", err)
	}
	defer s.Close()

	gotQB, err := s.GetPlatformConfig(ctx, "qqbot")
	if err != nil {
		t.Fatalf("升级后读取 qqbot 配置失败: %v", err)
	}
	if gotQB.Name != "qqbot" || gotQB.Platform != entity.PlatformQQBot || gotQB.QQBot.AppID != "old-app" || !gotQB.QQBot.Sandbox {
		t.Fatalf("升级后 qqbot 配置数据丢失或错误: %+v", gotQB)
	}
	ap, err := s.GetAgentPlatform(ctx, "PlumeBot")
	if err != nil {
		t.Fatalf("升级后读取 agent_platform 失败: %v", err)
	}
	if ap.PlatformConfig != "qqbot" || ap.ActivePlatformConfig != "qqbot" {
		t.Fatalf("升级后 agent_platform 未回填配置名: %+v", ap)
	}

	// 2. 新建第二个 qqbot 配置，测试引用保护与删除。
	if err := s.CreatePlatformConfig(ctx, entity.PlatformConfig{
		Name:        "qqbot-test",
		DisplayName: "沙箱测试",
		Platform:    entity.PlatformQQBot,
		QQBot:       entity.QQBotPlatformConfig{AppID: "test-app", ClientSecret: "test-sec", Sandbox: true},
	}); err != nil {
		t.Fatalf("CreatePlatformConfig 失败: %v", err)
	}
	if err := s.CreatePlatformConfig(ctx, entity.PlatformConfig{
		Name: "qqbot-test", Platform: entity.PlatformQQBot,
	}); !errors.Is(err, entity.ErrConflict) {
		t.Fatalf("重名 CreatePlatformConfig 应返回 ErrConflict, 实际: %v", err)
	}

	// qqbot 正被 PlumeBot 引用，删除应拦截。
	if err := s.DeletePlatformConfig(ctx, "qqbot"); !errors.Is(err, entity.ErrConflict) {
		t.Fatalf("被引用配置删除应返回 ErrConflict, 实际: %v", err)
	}
	refs, err := s.ListPlatformConfigRefAgents(ctx, "qqbot")
	if err != nil || len(refs) != 1 || refs[0] != "PlumeBot" {
		t.Fatalf("ListPlatformConfigRefAgents 不符: %+v err=%v", refs, err)
	}

	// qqbot-test 未被引用，可正常删除。
	if err := s.DeletePlatformConfig(ctx, "qqbot-test"); err != nil {
		t.Fatalf("删除未引用配置失败: %v", err)
	}
	if _, err := s.GetPlatformConfig(ctx, "qqbot-test"); !errors.Is(err, entity.ErrNotFound) {
		t.Fatalf("删除后查询应返回 ErrNotFound, 实际: %v", err)
	}
}
