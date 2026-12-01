-- admin_user：管理后台管理员账号
CREATE TABLE IF NOT EXISTS admin_user (
    id            INTEGER PRIMARY KEY AUTOINCREMENT,
    username      TEXT NOT NULL UNIQUE,
    password_hash TEXT NOT NULL,             -- bcrypt 散列
    created_at    INTEGER NOT NULL DEFAULT 0, -- Unix 秒
    updated_at    INTEGER NOT NULL DEFAULT 0  -- Unix 秒
);