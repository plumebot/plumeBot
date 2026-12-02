package sqlite

import (
	"context"
	"database/sql"
	"embed"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"

	_ "modernc.org/sqlite"
	_ "modernc.org/sqlite/vec"

	"plumebot/internal/domain/entity"
	"plumebot/pkg/logger"
)

//go:embed migrations/*.sql
var schemaFS embed.FS

type Storage struct {
	db *sql.DB
}

// Open 打开或创建 SQLite 数据库（启用 WAL 与立即写锁）并执行迁移。
func Open(dataDir string) (*Storage, error) {
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		return nil, fmt.Errorf("sqlite: 创建数据目录失败: %w", err)
	}

	dbPath := filepath.Join(dataDir, "plumebot.db")
	db, err := sql.Open("sqlite", "file:"+dbPath+"?_busy_timeout=5000&_journal_mode=WAL&_txlock=immediate")
	if err != nil {
		return nil, fmt.Errorf("sqlite: 打开数据库失败: %w", err)
	}

	if err := db.Ping(); err != nil {
		db.Close()
		return nil, fmt.Errorf("sqlite: 数据库连接失败: %w", err)
	}

	s := &Storage{db: db}

	if err := s.migrate(context.Background()); err != nil {
		db.Close()
		return nil, fmt.Errorf("sqlite: 建表失败: %w", err)
	}

	if _, err := s.compactIfNeeded(context.Background()); err != nil {
		logger.Warn("SQLite 启动空间回收失败，跳过紧缩", logger.Err(err))
	}

	logger.Info("SQLite 已打开", logger.S("path", dbPath), logger.S("journal_mode", "WAL"))
	return s, nil
}

func (s *Storage) Close() error {
	return s.db.Close()
}

const sqlCreateSchemaMigrations = `CREATE TABLE IF NOT EXISTS schema_migrations (
    version    TEXT PRIMARY KEY,                       -- 迁移文件名，如 "001_initial_schema.sql"
    applied_at TEXT NOT NULL DEFAULT (datetime('now'))
)`

// migrate 按文件名顺序在单事务内执行尚未应用的迁移脚本。
func (s *Storage) migrate(ctx context.Context) error {
	names, err := fs.Glob(schemaFS, "migrations/*.sql")
	if err != nil {
		return fmt.Errorf("列举迁移文件失败: %w", err)
	}
	sort.Strings(names)

	if _, err := s.db.ExecContext(ctx, sqlCreateSchemaMigrations); err != nil {
		logger.Error("创建 schema_migrations 失败", logger.Err(err))
		return fmt.Errorf("创建 schema_migrations 失败: %w", err)
	}
	applied, err := s.appliedMigrations(ctx)
	if err != nil {
		logger.Warn("读取已执行迁移失败", logger.Err(err))
		return err
	}

	for _, name := range names {
		version := filepath.Base(name)
		if applied[version] {
			continue
		}
		b, err := schemaFS.ReadFile(name)
		if err != nil {
			logger.Error("读取迁移文件失败", logger.S("version", version), logger.Err(err))
			return fmt.Errorf("读取迁移文件 %s 失败: %w", name, err)
		}
		tx, err := s.db.BeginTx(ctx, nil)
		if err != nil {
			logger.Error("开启迁移事务失败", logger.S("version", version), logger.Err(err))
			return fmt.Errorf("开启迁移事务 %s 失败: %w", version, err)
		}
		// 驱动按 SQLite 语法解析完整脚本，避免把触发器体内的分号误作语句边界。
		if _, err := tx.ExecContext(ctx, string(b)); err != nil {
			tx.Rollback()
			logger.Error("执行迁移失败", logger.S("version", version), logger.Err(err))
			return fmt.Errorf("执行迁移 %s 失败: %w", version, err)
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO schema_migrations (version) VALUES (?)`, version); err != nil {
			tx.Rollback()
			logger.Error("记录迁移版本失败", logger.S("version", version), logger.Err(err))
			return fmt.Errorf("记录迁移 %s 失败: %w", version, err)
		}
		if err := tx.Commit(); err != nil {
			logger.Error("提交迁移失败", logger.S("version", version), logger.Err(err))
			return fmt.Errorf("提交迁移 %s 失败: %w", version, err)
		}
		logger.Info("迁移已应用", logger.S("version", version))
	}
	return nil
}

func (s *Storage) appliedMigrations(ctx context.Context) (map[string]bool, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT version FROM schema_migrations`)
	if err != nil {
		return nil, fmt.Errorf("读取已执行迁移失败: %w", err)
	}
	defer rows.Close()
	applied := make(map[string]bool)
	for rows.Next() {
		var v string
		if err := rows.Scan(&v); err != nil {
			return nil, fmt.Errorf("扫描已执行迁移失败: %w", err)
		}
		applied[v] = true
	}
	return applied, rows.Err()
}

func (s *Storage) SaveMessage(ctx context.Context, sessionKey string, msg entity.Message) error {
	_, err := s.db.ExecContext(ctx, sqlSaveMessage,
		msg.MessageID, msg.GroupID, msg.UserID, marshalParts(msg.Parts), msg.Timestamp, msg.MessageType, sessionKey)
	return err
}

func (s *Storage) GetMessages(ctx context.Context, sessionKey string, limit, offset int) ([]entity.Message, error) {
	rows, err := s.db.QueryContext(ctx, sqlGetMessages, sessionKey, limit, offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []entity.Message
	for rows.Next() {
		var m entity.Message
		var parts string
		if err := rows.Scan(&m.MessageID, &m.GroupID, &m.UserID, &parts, &m.Timestamp, &m.MessageType); err != nil {
			return nil, err
		}
		json.Unmarshal([]byte(parts), &m.Parts)
		out = append(out, m)
	}
	return out, rows.Err()
}

func marshalParts(parts []entity.ContentPart) string {
	if len(parts) == 0 {
		return "[]"
	}
	b, err := json.Marshal(parts)
	if err != nil {
		return "[]"
	}
	return string(b)
}

func (s *Storage) UpdateMessageParts(ctx context.Context, messageID string, parts []entity.ContentPart) error {
	_, err := s.db.ExecContext(ctx, sqlUpdateMessageParts, marshalParts(parts), messageID)
	return err
}

func (s *Storage) SaveSummary(ctx context.Context, sum entity.Summary) error {
	keywords, _ := json.Marshal(sum.Keywords)
	decisions, _ := json.Marshal(sum.Decisions)
	isFused := 0
	if sum.Fused {
		isFused = 1
	}
	_, err := s.db.ExecContext(ctx, sqlSaveSummary,
		sum.ChatID, sum.Seq, sum.Text, string(keywords), string(decisions), sum.CreatedAt, sum.EventFrom, sum.EventTo, isFused)
	return err
}

func (s *Storage) ListSummaries(ctx context.Context, chatID string, limit int) ([]entity.Summary, error) {
	rows, err := s.db.QueryContext(ctx, sqlListSummaries, chatID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []entity.Summary
	for rows.Next() {
		var sum entity.Summary
		var keywords, decisions string
		var isFused int
		if err := rows.Scan(&sum.ChatID, &sum.Seq, &sum.Text, &keywords, &decisions, &sum.CreatedAt, &sum.EventFrom, &sum.EventTo, &isFused); err != nil {
			return nil, err
		}
		sum.Fused = isFused != 0
		json.Unmarshal([]byte(keywords), &sum.Keywords)
		json.Unmarshal([]byte(decisions), &sum.Decisions)
		out = append(out, sum)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
		out[i], out[j] = out[j], out[i]
	}
	return out, nil
}

func (s *Storage) UpsertGroupProfile(ctx context.Context, p entity.GroupProfile) error {
	topics, _ := json.Marshal(p.Topics)
	rules, _ := json.Marshal(p.Rules)
	atmosphere, _ := json.Marshal(p.Atmosphere)

	_, err := s.db.ExecContext(ctx, sqlUpsertGroupProfile,
		p.GroupID, p.Culture, string(topics), p.ActiveHours, string(rules), string(atmosphere))
	return err
}

func (s *Storage) GetGroupProfile(ctx context.Context, groupID string) (*entity.GroupProfile, error) {
	row := s.db.QueryRowContext(ctx, sqlGetGroupProfile, groupID)

	var p entity.GroupProfile
	var topics, rules, atmosphere string
	if err := row.Scan(&p.GroupID, &p.Culture, &topics, &p.ActiveHours, &rules, &atmosphere); err != nil {
		if err == sql.ErrNoRows {
			return nil, entity.ErrNotFound
		}
		return nil, err
	}
	json.Unmarshal([]byte(topics), &p.Topics)
	json.Unmarshal([]byte(rules), &p.Rules)
	json.Unmarshal([]byte(atmosphere), &p.Atmosphere)
	return &p, nil
}

func (s *Storage) AddJargon(ctx context.Context, groupID, jargon string) error {
	_, err := s.db.ExecContext(ctx, sqlAddJargon, groupID, jargon)
	return err
}

func (s *Storage) ListJargon(ctx context.Context, groupID string) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, sqlListJargon, groupID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []string
	for rows.Next() {
		var j string
		if err := rows.Scan(&j); err != nil {
			return nil, err
		}
		out = append(out, j)
	}
	return out, rows.Err()
}

func (s *Storage) DeleteJargon(ctx context.Context, groupID, jargon string) error {
	_, err := s.db.ExecContext(ctx, sqlDeleteJargon, groupID, jargon)
	return err
}

func (s *Storage) ListConfirmedJargon(ctx context.Context, groupID string) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, sqlListConfirmedJargon, groupID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []string
	for rows.Next() {
		var j string
		if err := rows.Scan(&j); err != nil {
			return nil, err
		}
		out = append(out, j)
	}
	return out, rows.Err()
}

func (s *Storage) ConfirmJargon(ctx context.Context, groupID, jargon string) error {
	res, err := s.db.ExecContext(ctx, sqlConfirmJargon, groupID, jargon)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil {
		return err
	} else if n == 0 {
		return entity.ErrNotFound
	}
	return nil
}

func (s *Storage) AddMemberFact(ctx context.Context, groupID, userID, fact string) error {
	_, err := s.db.ExecContext(ctx, sqlAddMemberFact, groupID, userID, fact)
	return err
}

func (s *Storage) ListMemberFacts(ctx context.Context, groupID, userID string) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, sqlListMemberFacts, groupID, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []string
	for rows.Next() {
		var f string
		if err := rows.Scan(&f); err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

func (s *Storage) DeleteMemberFact(ctx context.Context, groupID, userID, fact string) error {
	_, err := s.db.ExecContext(ctx, sqlDeleteMemberFact, groupID, userID, fact)
	return err
}

func (s *Storage) InsertPersona(ctx context.Context, p entity.Persona) (int64, error) {
	res, err := s.db.ExecContext(ctx, sqlInsertPersona, p.Agent, p.Name, p.SystemPrompt)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

func (s *Storage) UpdatePersona(ctx context.Context, p entity.Persona) error {
	_, err := s.db.ExecContext(ctx, sqlUpdatePersona, p.Agent, p.Name, p.SystemPrompt, p.ID)
	return err
}

func (s *Storage) GetPersona(ctx context.Context, id int64) (*entity.Persona, error) {
	row := s.db.QueryRowContext(ctx, sqlGetPersona, id)

	var p entity.Persona
	if err := row.Scan(&p.ID, &p.Agent, &p.Name, &p.SystemPrompt); err != nil {
		if err == sql.ErrNoRows {
			return nil, entity.ErrNotFound
		}
		return nil, err
	}
	return &p, nil
}

func (s *Storage) GetPersonaByAgent(ctx context.Context, agent string) (*entity.Persona, error) {
	row := s.db.QueryRowContext(ctx, sqlGetPersonaByAgent, agent)

	var p entity.Persona
	if err := row.Scan(&p.ID, &p.Agent, &p.Name, &p.SystemPrompt); err != nil {
		if err == sql.ErrNoRows {
			return nil, entity.ErrNotFound
		}
		return nil, err
	}
	return &p, nil
}

func (s *Storage) UpsertBotState(ctx context.Context, st entity.BotState) error {
	_, err := s.db.ExecContext(ctx, sqlUpsertBotState, st.GroupID, st.State)
	return err
}

func (s *Storage) GetBotState(ctx context.Context, groupID string) (*entity.BotState, error) {
	row := s.db.QueryRowContext(ctx, sqlGetBotState, groupID)

	var st entity.BotState
	if err := row.Scan(&st.GroupID, &st.State); err != nil {
		if err == sql.ErrNoRows {
			return nil, entity.ErrNotFound
		}
		return nil, err
	}
	return &st, nil
}

func (s *Storage) UpsertGroupConfig(ctx context.Context, cfg entity.GroupConfig) error {
	_, err := s.db.ExecContext(ctx, sqlUpsertGroupConfig,
		cfg.GroupID, cfg.Mode, cfg.EnergyMax, cfg.EnergyCost, cfg.EnergyRecover,
		cfg.EnergyThreshold, cfg.CooldownSeconds, cfg.ConsecutiveLimit, cfg.RestSeconds,
		cfg.QuietHoursStart, cfg.QuietHoursEnd, cfg.ShortMessageChars, cfg.GroupMgmtEnabled)
	return err
}

func (s *Storage) GetGroupConfig(ctx context.Context, groupID string) (*entity.GroupConfig, error) {
	row := s.db.QueryRowContext(ctx, sqlGetGroupConfig, groupID)

	var c entity.GroupConfig
	if err := row.Scan(&c.GroupID, &c.Mode, &c.EnergyMax, &c.EnergyCost, &c.EnergyRecover,
		&c.EnergyThreshold, &c.CooldownSeconds, &c.ConsecutiveLimit, &c.RestSeconds,
		&c.QuietHoursStart, &c.QuietHoursEnd, &c.ShortMessageChars, &c.GroupMgmtEnabled); err != nil {
		if err == sql.ErrNoRows {
			return nil, entity.ErrNotFound
		}
		return nil, err
	}
	return &c, nil
}
