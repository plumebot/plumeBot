-- group_config：新增群管理开关列（0=关 1=开）
ALTER TABLE group_config ADD COLUMN group_mgmt_enabled INTEGER NOT NULL DEFAULT 1;
