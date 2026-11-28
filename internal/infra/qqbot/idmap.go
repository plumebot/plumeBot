package qqbot

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	_ "modernc.org/sqlite"

	"plumebot/internal/domain/entity"
	"plumebot/pkg/logger"
)

// idMapMigrationsFS 内嵌 qqbot_idmap.db 私有迁移脚本。
//
//go:embed migrations/*.sql
var idMapMigrationsFS embed.FS

const (
	// IDKindGroup 表示 QQ 官方群聊 group_openid 映射类型。
	IDKindGroup = "group"
	// IDKindUser 表示 QQ 官方用户 member_openid / user_openid 映射类型。
	IDKindUser = "user"
	// IDKindBot 表示 QQ 官方机器人自身 app_id 映射类型。
	IDKindBot = "bot"

	// IDMapDBFileName 是 infra/qqbot 私有映射数据库文件名（独立于主库 plumebot.db）。
	IDMapDBFileName = "qqbot_idmap.db"

	// 800 号段边界：80000000001 ～ 80999999999（11 位纯数字，容量 10 亿，不与 810 微信预留号段冲突）。
	minShortID int64 = 80000000001
	maxShortID int64 = 80999999999
)

// IDRecord 表示一条 openid ↔ 800xxxxxxxx 持久化映射记录。
type IDRecord struct {
	ShortID   string
	Kind      string
	OpenID    string
	CreatedAt int64
}

type idKey struct {
	kind   string
	openid string
}

type idVal struct {
	kind   string
	openid string
}

// IDMap 维护腾讯 QQ 官方机器人 openid 与内部 11 位纯数字（800 号段）的双向持久化映射与内存缓存。
type IDMap struct {
	db       *sql.DB
	readOnly bool

	mu        sync.RWMutex
	toShort   map[idKey]string
	toOpenID  map[string]idVal
	closed    bool
	closeOnce sync.Once
	closeErr  error
}

// OpenIDMap 打开（或创建）dataDir/qqbot_idmap.db 并自动执行内嵌迁移。
func OpenIDMap(dataDir string) (*IDMap, error) {
	if strings.TrimSpace(dataDir) == "" {
		return nil, errors.New("qqbot idmap: dataDir 不能为空")
	}
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		return nil, fmt.Errorf("qqbot idmap: 创建数据目录失败: %w", err)
	}

	dbPath := filepath.Join(dataDir, IDMapDBFileName)
	db, err := sql.Open("sqlite", "file:"+filepath.ToSlash(dbPath)+"?_busy_timeout=5000&_journal_mode=WAL")
	if err != nil {
		return nil, fmt.Errorf("qqbot idmap: 打开数据库失败: %w", err)
	}
	if err := db.Ping(); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("qqbot idmap: 数据库连接失败: %w", err)
	}

	m := &IDMap{
		db:       db,
		toShort:  make(map[idKey]string),
		toOpenID: make(map[string]idVal),
	}
	if err := m.migrate(context.Background()); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("qqbot idmap: 迁移失败: %w", err)
	}

	logger.Info("QQBot ID 映射库已打开", logger.S("path", dbPath))
	return m, nil
}

// OpenIDMapReadOnly 以纯只读方式打开已存在的 dataDir/qqbot_idmap.db（供 CLI 排障反查使用）；
// 库文件不存在时返回 entity.ErrNotFound，绝不创建目录或数据库文件。
func OpenIDMapReadOnly(dataDir string) (*IDMap, error) {
	if strings.TrimSpace(dataDir) == "" {
		return nil, entity.ErrNotFound
	}
	dbPath := filepath.Join(dataDir, IDMapDBFileName)
	info, err := os.Stat(dbPath)
	if errors.Is(err, os.ErrNotExist) {
		return nil, entity.ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("qqbot idmap: 检查数据库文件失败: %w", err)
	}
	if info.IsDir() {
		return nil, fmt.Errorf("qqbot idmap: %s 是目录而非数据库文件", dbPath)
	}

	db, err := sql.Open("sqlite", "file:"+filepath.ToSlash(dbPath)+"?mode=ro&_busy_timeout=5000")
	if err != nil {
		return nil, fmt.Errorf("qqbot idmap: 只读打开数据库失败: %w", err)
	}
	if err := db.Ping(); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("qqbot idmap: 只读连接数据库失败: %w", err)
	}

	return &IDMap{
		db:       db,
		readOnly: true,
		toShort:  make(map[idKey]string),
		toOpenID: make(map[string]idVal),
	}, nil
}

// Close 幂等关闭底层 SQLite 连接。
func (m *IDMap) Close() error {
	m.closeOnce.Do(func() {
		m.mu.Lock()
		m.closed = true
		db := m.db
		m.mu.Unlock()
		if db != nil {
			m.closeErr = db.Close()
		}
	})
	return m.closeErr
}

// ResolveOrCreate 将 (kind, openid) 解析或持久化分配为稳定的 11 位数字短号（800xxxxxxxx）。
// 读锁命中直接返回；未命中加写锁双重检查后执行 INSERT OR IGNORE + SELECT，确保高并发下同一 openid 绝不分配两个短号。
func (m *IDMap) ResolveOrCreate(kind, openid string) (string, error) {
	kind = strings.TrimSpace(kind)
	openid = strings.TrimSpace(openid)
	if !isValidIDKind(kind) {
		return "", fmt.Errorf("qqbot idmap: 非法 kind %q（仅允许 group/user/bot）", kind)
	}
	if openid == "" {
		return "", errors.New("qqbot idmap: openid 不能为空")
	}
	if m.readOnly {
		return "", errors.New("qqbot idmap: 只读实例不支持写入分配")
	}

	key := idKey{kind: kind, openid: openid}

	m.mu.RLock()
	if m.closed {
		m.mu.RUnlock()
		return "", entity.ErrClosed
	}
	if shortID, ok := m.toShort[key]; ok {
		m.mu.RUnlock()
		return shortID, nil
	}
	m.mu.RUnlock()

	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return "", entity.ErrClosed
	}
	if shortID, ok := m.toShort[key]; ok {
		return shortID, nil
	}

	ctx := context.Background()
	var rawID int64
	err := m.db.QueryRowContext(ctx, sqlSelectShortIDByKindOpenID, kind, openid).Scan(&rawID)
	if errors.Is(err, sql.ErrNoRows) {
		now := time.Now().Unix()
		if _, execErr := m.db.ExecContext(ctx, sqlInsertIDMapIgnore, kind, openid, now); execErr != nil {
			return "", fmt.Errorf("qqbot idmap: 写入映射失败: %w", execErr)
		}
		err = m.db.QueryRowContext(ctx, sqlSelectShortIDByKindOpenID, kind, openid).Scan(&rawID)
	}
	if err != nil {
		return "", fmt.Errorf("qqbot idmap: 查询映射 short_id 失败: %w", err)
	}
	if rawID < minShortID || rawID > maxShortID {
		return "", fmt.Errorf("qqbot idmap: 分配的 short_id %d 超出 800 号段范围 [%d, %d]", rawID, minShortID, maxShortID)
	}

	shortStr := strconv.FormatInt(rawID, 10)
	m.toShort[key] = shortStr
	m.toOpenID[shortStr] = idVal{kind: kind, openid: openid}
	return shortStr, nil
}

// LookupOpenID 根据 11 位数字短号反查对应的 kind 与原始 openid。
// 优先查询内存缓存；未命中时释放读锁再回源查询一次数据库，查中后加写锁双重检查回填缓存。
func (m *IDMap) LookupOpenID(shortID string) (kind string, openid string, ok bool) {
	shortID = strings.TrimSpace(shortID)
	rawID, err := parseShortID(shortID)
	if err != nil {
		return "", "", false
	}

	m.mu.RLock()
	if m.closed {
		m.mu.RUnlock()
		return "", "", false
	}
	if val, hit := m.toOpenID[shortID]; hit {
		m.mu.RUnlock()
		return val.kind, val.openid, true
	}
	db := m.db
	m.mu.RUnlock()

	var k, oid string
	if err := db.QueryRowContext(context.Background(), sqlSelectOpenIDByShortID, rawID).Scan(&k, &oid); err != nil {
		if !errors.Is(err, sql.ErrNoRows) && !m.isClosed() {
			logger.Warn("QQBot ID 映射按 short_id 反查失败",
				logger.S("short_id", shortID),
				logger.Err(err))
		}
		return "", "", false
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return "", "", false
	}
	if val, hit := m.toOpenID[shortID]; hit {
		return val.kind, val.openid, true
	}

	m.toOpenID[shortID] = idVal{kind: k, openid: oid}
	m.toShort[idKey{kind: k, openid: oid}] = shortID
	return k, oid, true
}

func (m *IDMap) isClosed() bool {
	m.mu.RLock()
	closed := m.closed
	m.mu.RUnlock()
	return closed
}

// LookupByOpenID 查询指定原始 openid 关联的全部映射记录（按 short_id 升序）。
func (m *IDMap) LookupByOpenID(openid string) ([]IDRecord, error) {
	openid = strings.TrimSpace(openid)
	if openid == "" {
		return nil, nil
	}

	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.closed {
		return nil, entity.ErrClosed
	}

	rows, err := m.db.QueryContext(context.Background(), sqlSelectRecordsByOpenID, openid)
	if err != nil {
		return nil, fmt.Errorf("qqbot idmap: 按 openid 查询失败: %w", err)
	}
	defer rows.Close()

	var out []IDRecord
	for rows.Next() {
		var rawID int64
		var rec IDRecord
		if err := rows.Scan(&rawID, &rec.Kind, &rec.OpenID, &rec.CreatedAt); err != nil {
			return nil, fmt.Errorf("qqbot idmap: 扫描映射记录失败: %w", err)
		}
		rec.ShortID = strconv.FormatInt(rawID, 10)
		out = append(out, rec)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("qqbot idmap: 遍历映射记录失败: %w", err)
	}
	return out, nil
}

func (m *IDMap) migrate(ctx context.Context) error {
	names, err := fs.Glob(idMapMigrationsFS, "migrations/*.sql")
	if err != nil {
		return fmt.Errorf("列举迁移文件失败: %w", err)
	}
	sort.Strings(names)

	if _, err := m.db.ExecContext(ctx, sqlCreateSchemaMigrations); err != nil {
		return fmt.Errorf("创建 schema_migrations 失败: %w", err)
	}
	applied, err := m.appliedMigrations(ctx)
	if err != nil {
		return err
	}

	for _, name := range names {
		version := filepath.Base(name)
		if applied[version] {
			continue
		}
		script, err := idMapMigrationsFS.ReadFile(name)
		if err != nil {
			return fmt.Errorf("读取迁移文件 %s 失败: %w", version, err)
		}
		tx, err := m.db.BeginTx(ctx, nil)
		if err != nil {
			return fmt.Errorf("开启迁移事务 %s 失败: %w", version, err)
		}
		if _, err := tx.ExecContext(ctx, string(script)); err != nil {
			_ = tx.Rollback()
			return fmt.Errorf("执行迁移 %s 失败: %w", version, err)
		}
		if _, err := tx.ExecContext(ctx, sqlInsertSchemaMigration, version); err != nil {
			_ = tx.Rollback()
			return fmt.Errorf("记录迁移版本 %s 失败: %w", version, err)
		}
		if err := tx.Commit(); err != nil {
			return fmt.Errorf("提交迁移事务 %s 失败: %w", version, err)
		}
		logger.Info("QQBot ID 映射迁移已应用", logger.S("version", version))
	}
	return nil
}

func (m *IDMap) appliedMigrations(ctx context.Context) (map[string]bool, error) {
	rows, err := m.db.QueryContext(ctx, sqlSelectAppliedMigrations)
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

func isValidIDKind(kind string) bool {
	return kind == IDKindGroup || kind == IDKindUser || kind == IDKindBot
}

func parseShortID(s string) (int64, error) {
	if len(s) != 11 {
		return 0, errors.New("invalid short_id length")
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return 0, errors.New("non-digit short_id")
		}
	}
	v, err := strconv.ParseInt(s, 10, 64)
	if err != nil || v < minShortID || v > maxShortID {
		return 0, errors.New("short_id out of 800 range")
	}
	return v, nil
}
