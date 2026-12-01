package qqbot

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
