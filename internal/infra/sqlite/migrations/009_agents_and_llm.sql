-- llm_models：全局 LLM 模型端点池
CREATE TABLE IF NOT EXISTS llm_models (
    name        TEXT    PRIMARY KEY CHECK (length(trim(name)) > 0),
    provider    TEXT    NOT NULL DEFAULT 'openai',
    base_url    TEXT    NOT NULL DEFAULT '',
    api_key     TEXT    NOT NULL DEFAULT '',
    model       TEXT    NOT NULL CHECK (length(trim(model)) > 0),
    temperature REAL,                                       -- NULL 使用模型默认
    max_tokens  INTEGER NOT NULL DEFAULT 0,                 -- <=0 不限
    updated_at  INTEGER NOT NULL DEFAULT 0
);

-- llm_settings：全局 LLM 与向量召回设置
CREATE TABLE IF NOT EXISTS llm_settings (
    id                    INTEGER PRIMARY KEY CHECK (id = 1),
    timeout_seconds       INTEGER NOT NULL DEFAULT 60,
    embedding_model       TEXT    NOT NULL DEFAULT '',      -- 空关闭向量召回
    recall_min_similarity REAL    NOT NULL DEFAULT 0.45,
    updated_at            INTEGER NOT NULL DEFAULT 0
);

-- agents：多智能体配置主表
CREATE TABLE IF NOT EXISTS agents (
    name                    TEXT    PRIMARY KEY CHECK (length(trim(name)) > 0),
    description             TEXT    NOT NULL DEFAULT '',
    is_active               INTEGER NOT NULL DEFAULT 0 CHECK (is_active IN (0, 1)),
    chat_model              TEXT    NOT NULL DEFAULT '',    -- 引用 llm_models.name
    vision_model            TEXT    NOT NULL DEFAULT '',    -- 引用 llm_models.name
    temperature             REAL,                           -- NULL 继承 chat_model
    max_tokens              INTEGER NOT NULL DEFAULT 0,     -- <=0 继承 chat_model
    tools_enabled           TEXT    NOT NULL DEFAULT '[]',  -- JSON array
    facts_per_member        INTEGER NOT NULL DEFAULT 3,
    jargon_cap              INTEGER NOT NULL DEFAULT 20,
    describe_recent_rounds  INTEGER NOT NULL DEFAULT 5,
    describe_per_turn_cap   INTEGER NOT NULL DEFAULT 10,
    created_at              INTEGER NOT NULL DEFAULT 0,
    updated_at              INTEGER NOT NULL DEFAULT 0
);

-- 全局最多存在一个活跃 Agent
CREATE UNIQUE INDEX IF NOT EXISTS idx_agents_single_active
    ON agents(is_active) WHERE is_active = 1;
