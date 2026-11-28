package qqbot

// queries.go 集中存放 qqbot_idmap.db 的全部 SQL 语句常量（遵守 CLAUDE.md §7 规则 10）。

const (
	sqlCreateSchemaMigrations = `CREATE TABLE IF NOT EXISTS schema_migrations (
    version    TEXT PRIMARY KEY,
    applied_at TEXT NOT NULL DEFAULT (datetime('now'))
)`

	sqlSelectAppliedMigrations = `SELECT version FROM schema_migrations`

	sqlInsertSchemaMigration = `INSERT INTO schema_migrations (version) VALUES (?)`

	sqlInsertIDMapIgnore = `INSERT OR IGNORE INTO qqbot_id_map (kind, openid, created_at) VALUES (?, ?, ?)`

	sqlSelectShortIDByKindOpenID = `SELECT short_id FROM qqbot_id_map WHERE kind = ? AND openid = ?`

	sqlSelectOpenIDByShortID = `SELECT kind, openid FROM qqbot_id_map WHERE short_id = ?`

	sqlSelectRecordsByOpenID = `SELECT short_id, kind, openid, created_at FROM qqbot_id_map WHERE openid = ? ORDER BY short_id ASC`
)
