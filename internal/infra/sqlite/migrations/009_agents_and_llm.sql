-- Migration: 009_agents_and_llm
-- 描述: 全局 LLM 模型端点池、全局 LLM/向量底座设置与多智能体主表。

CREATE TABLE IF NOT EXISTS llm_models (
    name        TEXT    PRIMARY KEY CHECK (length(trim(name)) > 0),
    provider    TEXT    NOT NULL DEFAULT 'openai',
    base_url    TEXT    NOT NULL DEFAULT '',
    api_key     TEXT    NOT NULL DEFAULT '',
    model       TEXT    NOT NULL CHECK (length(trim(model)) > 0),
    temperature REAL,                                       -- NULL 表示不传，使用模型默认
    max_tokens  INTEGER NOT NULL DEFAULT 0,                 -- <=0 表示不限
    updated_at  INTEGER NOT NULL DEFAULT 0
);

CREATE TABLE IF NOT EXISTS llm_settings (
    id                    INTEGER PRIMARY KEY CHECK (id = 1),
    timeout_seconds       INTEGER NOT NULL DEFAULT 60,
    embedding_model       TEXT    NOT NULL DEFAULT '',      -- 引用 llm_models.name，空=关闭向量召回
    recall_min_similarity REAL    NOT NULL DEFAULT 0.45,
    updated_at            INTEGER NOT NULL DEFAULT 0
);

CREATE TABLE IF NOT EXISTS agents (
    name                    TEXT    PRIMARY KEY CHECK (length(trim(name)) > 0),
    description             TEXT    NOT NULL DEFAULT '',
    is_active               INTEGER NOT NULL DEFAULT 0 CHECK (is_active IN (0, 1)),
    chat_model              TEXT    NOT NULL DEFAULT '',    -- 引用 llm_models.name（空=首条可用模型兜底）
    vision_model            TEXT    NOT NULL DEFAULT '',    -- 引用 llm_models.name（空=关闭图片描述）
    temperature             REAL,                           -- NULL=继承所选 chat_model 的 temperature
    max_tokens              INTEGER NOT NULL DEFAULT 0,     -- <=0=继承所选 chat_model 的 max_tokens
    tools_enabled           TEXT    NOT NULL DEFAULT '[]',  -- JSON 字符串数组（启用工具名）
    facts_per_member        INTEGER NOT NULL DEFAULT 3,
    jargon_cap              INTEGER NOT NULL DEFAULT 20,
    describe_recent_rounds  INTEGER NOT NULL DEFAULT 5,
    describe_per_turn_cap   INTEGER NOT NULL DEFAULT 10,
    created_at              INTEGER NOT NULL DEFAULT 0,
    updated_at              INTEGER NOT NULL DEFAULT 0
);

-- 强约束：全局至多存在一个 is_active = 1 的生效 Agent。
CREATE UNIQUE INDEX IF NOT EXISTS idx_agents_single_active
    ON agents(is_active) WHERE is_active = 1;
