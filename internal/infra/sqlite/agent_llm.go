package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	"plumebot/internal/domain/entity"
	"plumebot/pkg/config"
)

type rowQuerier interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// ──────────────────────────── llm_models ────────────────────────────

// GetLLMModel 按名称查询模型端点配置；不存在时返回 entity.ErrNotFound。
func (s *Storage) GetLLMModel(ctx context.Context, name string) (*entity.LLMModel, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return nil, entity.ErrNotFound
	}
	return scanLLMModel(s.db.QueryRowContext(ctx, sqlGetLLMModel, name))
}

// ListLLMModels 列出全部模型端点配置（按 name 升序）。
func (s *Storage) ListLLMModels(ctx context.Context) ([]entity.LLMModel, error) {
	rows, err := s.db.QueryContext(ctx, sqlListLLMModels)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]entity.LLMModel, 0)
	for rows.Next() {
		m, err := scanLLMModelRows(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// CreateLLMModel 新增模型端点配置；重名时返回 entity.ConflictError（匹配 ErrConflict）。
func (s *Storage) CreateLLMModel(ctx context.Context, model entity.LLMModel) error {
	norm, err := normalizeLLMModel(model)
	if err != nil {
		return err
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	var exists int
	if err := tx.QueryRowContext(ctx, sqlExistsLLMModel, norm.Name).Scan(&exists); err != nil {
		return err
	}
	if exists == 1 {
		return entity.ConflictErrorf("模型 %q 已存在", norm.Name)
	}

	if _, err := tx.ExecContext(ctx, sqlInsertLLMModel,
		norm.Name, norm.Provider, norm.BaseURL, norm.APIKey, norm.Model,
		nullFloat64(norm.Temperature), norm.MaxTokens, norm.UpdatedAt,
	); err != nil {
		if isUniqueConstraint(err) {
			return entity.ConflictErrorf("模型 %q 已存在", norm.Name)
		}
		return err
	}
	return tx.Commit()
}

// UpsertLLMModel 幂等写入或更新指定模型端点配置。
func (s *Storage) UpsertLLMModel(ctx context.Context, model entity.LLMModel) error {
	norm, err := normalizeLLMModel(model)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, sqlUpsertLLMModel,
		norm.Name, norm.Provider, norm.BaseURL, norm.APIKey, norm.Model,
		nullFloat64(norm.Temperature), norm.MaxTokens, norm.UpdatedAt,
	)
	return err
}

// DeleteLLMModel 单事务校验存在性与引用关系后删除模型端点；
// 不存在返回 entity.ErrNotFound，被任一 Agent 或全局向量模型引用返回 entity.ConflictError。
func (s *Storage) DeleteLLMModel(ctx context.Context, name string) error {
	name = strings.TrimSpace(name)
	if name == "" {
		return entity.ErrNotFound
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	var exists int
	if err := tx.QueryRowContext(ctx, sqlExistsLLMModel, name).Scan(&exists); err != nil {
		return err
	}
	if exists == 0 {
		return entity.ErrNotFound
	}

	refs, err := collectModelReferences(ctx, tx, name)
	if err != nil {
		return err
	}
	if len(refs) > 0 {
		return entity.ConflictErrorf("模型 %q 正被引用，禁止删除（引用方：%s）", name, strings.Join(refs, "、"))
	}

	res, err := tx.ExecContext(ctx, sqlDeleteLLMModel, name)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return entity.ErrNotFound
	}
	return tx.Commit()
}

func collectModelReferences(ctx context.Context, tx *sql.Tx, modelName string) ([]string, error) {
	rows, err := tx.QueryContext(ctx, sqlListAgentsReferencingModel, modelName, modelName)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var refs []string
	for rows.Next() {
		var agentName, chatModel, visionModel string
		if err := rows.Scan(&agentName, &chatModel, &visionModel); err != nil {
			return nil, err
		}
		var roles []string
		if chatModel == modelName {
			roles = append(roles, "对话模型")
		}
		if visionModel == modelName {
			roles = append(roles, "视觉模型")
		}
		refs = append(refs, fmt.Sprintf("Agent %s(%s)", agentName, strings.Join(roles, "/")))
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	var timeoutSec int
	var embModel string
	var minSim float64
	var updatedAt int64
	qErr := tx.QueryRowContext(ctx, sqlGetLLMSettings).Scan(&timeoutSec, &embModel, &minSim, &updatedAt)
	if qErr == nil && strings.TrimSpace(embModel) == modelName {
		refs = append(refs, "全局向量模型(embedding_model)")
	} else if qErr != nil && !errors.Is(qErr, sql.ErrNoRows) {
		return nil, qErr
	}

	var totalModels int
	if err := tx.QueryRowContext(ctx, sqlCountLLMModels).Scan(&totalModels); err != nil {
		return nil, err
	}
	if totalModels <= 1 {
		emptyRows, err := tx.QueryContext(ctx, sqlListAgentsWithEmptyChatModel)
		if err != nil {
			return nil, err
		}
		defer emptyRows.Close()
		for emptyRows.Next() {
			var agentName string
			if err := emptyRows.Scan(&agentName); err != nil {
				return nil, err
			}
			refs = append(refs, fmt.Sprintf("Agent %s(默认首条对话模型兜底)", agentName))
		}
		if err := emptyRows.Err(); err != nil {
			return nil, err
		}
	}
	return refs, nil
}

// ──────────────────────────── llm_settings ────────────────────────────

// GetLLMSettings 查询全局 LLM 与向量底座设置；尚未初始化时返回 entity.ErrNotFound。
func (s *Storage) GetLLMSettings(ctx context.Context) (*entity.LLMSettings, error) {
	var st entity.LLMSettings
	err := s.db.QueryRowContext(ctx, sqlGetLLMSettings).Scan(
		&st.TimeoutSeconds, &st.EmbeddingModel, &st.RecallMinSimilarity, &st.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, entity.ErrNotFound
		}
		return nil, err
	}
	return &st, nil
}

// UpsertLLMSettings 写入或更新全局 LLM 与向量底座设置（单行 id=1）。
func (s *Storage) UpsertLLMSettings(ctx context.Context, settings entity.LLMSettings) error {
	norm, err := normalizeLLMSettings(settings)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, sqlUpsertLLMSettings,
		norm.TimeoutSeconds, norm.EmbeddingModel, norm.RecallMinSimilarity, norm.UpdatedAt,
	)
	return err
}

// ──────────────────────────── agents（单条 LEFT JOIN + 单事务 CRUD）────────────────────────────

// GetAgent 通过单条 LEFT JOIN 查询完整 Agent 聚合视图；不存在返回 entity.ErrNotFound。
func (s *Storage) GetAgent(ctx context.Context, name string) (*entity.AgentProfile, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return nil, entity.ErrNotFound
	}
	return queryAgentProfile(ctx, s.db, sqlGetAgentProfile, name)
}

// GetActiveAgent 通过单条 LEFT JOIN 查询全局唯一活跃（is_active=1）的 Agent；不存在返回 entity.ErrNotFound。
func (s *Storage) GetActiveAgent(ctx context.Context) (*entity.AgentProfile, error) {
	return queryAgentProfile(ctx, s.db, sqlGetActiveAgentProfile)
}

// ListAgents 通过单条 LEFT JOIN 列出全部 Agent 聚合视图（活跃优先，按创建时间与名称升序）。
func (s *Storage) ListAgents(ctx context.Context) ([]entity.AgentProfile, error) {
	rows, err := s.db.QueryContext(ctx, sqlListAgentProfiles)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]entity.AgentProfile, 0)
	for rows.Next() {
		ap, err := scanAgentProfile(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, ap)
	}
	return out, rows.Err()
}

// CreateAgent 单事务创建 Agent 主表、persona 与 agent_platform；重名或活跃冲突返回 entity.ConflictError。
func (s *Storage) CreateAgent(ctx context.Context, profile entity.AgentProfile) error {
	norm, err := normalizeAgentProfile(profile)
	if err != nil {
		return err
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	var exists int
	if err := tx.QueryRowContext(ctx, sqlExistsAgent, norm.Name).Scan(&exists); err != nil {
		return err
	}
	if exists == 1 {
		return entity.ConflictErrorf("Agent %q 已存在", norm.Name)
	}

	if norm.IsActive {
		var activeName string
		qErr := tx.QueryRowContext(ctx, sqlGetActiveAgentName).Scan(&activeName)
		if qErr == nil && activeName != "" {
			return entity.ConflictErrorf("已存在当前生效的 Agent %q，不能直接新增第二个活跃 Agent", activeName)
		} else if qErr != nil && !errors.Is(qErr, sql.ErrNoRows) {
			return qErr
		}
	}

	now := time.Now().Unix()
	createdAt := norm.CreatedAt
	if createdAt <= 0 {
		createdAt = now
	}
	updatedAt := norm.UpdatedAt
	if updatedAt <= 0 {
		updatedAt = now
	}

	if _, err := tx.ExecContext(ctx, sqlInsertAgent,
		norm.Name, norm.Description, boolToInt(norm.IsActive),
		norm.ChatModel, norm.VisionModel, nullFloat64(norm.Temperature), norm.MaxTokens,
		marshalToolsEnabled(norm.ToolsEnabled),
		norm.Prompt.FactsPerMember, norm.Prompt.JargonCap, norm.Prompt.DescribeRecentRounds, norm.Prompt.DescribePerTurnCap,
		createdAt, updatedAt,
	); err != nil {
		if isUniqueConstraint(err) {
			return entity.ConflictErrorf("Agent %q 已存在或活跃状态冲突", norm.Name)
		}
		return err
	}
	if _, err := tx.ExecContext(ctx, sqlUpsertPersona, norm.Name, norm.DisplayName, norm.SystemPrompt); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, sqlUpsertAgentPlatform, norm.Name, norm.Platform, "", updatedAt); err != nil {
		return err
	}
	return tx.Commit()
}

// UpdateAgent 单事务更新 Agent 主表、persona 与 agent_platform（保留既有 is_active/created_at/active_platform）；
// 仅当目标 Agent 为当前生效或待重启核销实例且平台发生变更时，同事务清理未执行 plugin_schedules。
func (s *Storage) UpdateAgent(ctx context.Context, profile entity.AgentProfile) (entity.AgentUpdateResult, error) {
	norm, err := normalizeAgentProfile(profile)
	if err != nil {
		return entity.AgentUpdateResult{}, err
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return entity.AgentUpdateResult{}, err
	}
	defer tx.Rollback()

	existing, err := queryAgentProfile(ctx, tx, sqlGetAgentProfile, norm.Name)
	if err != nil {
		return entity.AgentUpdateResult{}, err
	}

	platformChanged := norm.Platform != existing.Platform
	var cleared int64
	if platformChanged && (existing.IsActive || existing.ActivePlatform != "") {
		res, err := tx.ExecContext(ctx, sqlDeleteAllPluginSchedules)
		if err != nil {
			return entity.AgentUpdateResult{}, err
		}
		cleared, err = res.RowsAffected()
		if err != nil {
			return entity.AgentUpdateResult{}, err
		}
	}

	updatedAt := norm.UpdatedAt
	if updatedAt <= 0 {
		updatedAt = time.Now().Unix()
	}

	if _, err := tx.ExecContext(ctx, sqlUpdateAgent,
		norm.Description, norm.ChatModel, norm.VisionModel, nullFloat64(norm.Temperature), norm.MaxTokens,
		marshalToolsEnabled(norm.ToolsEnabled),
		norm.Prompt.FactsPerMember, norm.Prompt.JargonCap, norm.Prompt.DescribeRecentRounds, norm.Prompt.DescribePerTurnCap,
		updatedAt, norm.Name,
	); err != nil {
		return entity.AgentUpdateResult{}, err
	}
	if _, err := tx.ExecContext(ctx, sqlUpsertPersona, norm.Name, norm.DisplayName, norm.SystemPrompt); err != nil {
		return entity.AgentUpdateResult{}, err
	}
	if _, err := tx.ExecContext(ctx, sqlUpsertAgentPlatform, norm.Name, norm.Platform, "", updatedAt); err != nil {
		return entity.AgentUpdateResult{}, err
	}

	updated, err := queryAgentProfile(ctx, tx, sqlGetAgentProfile, norm.Name)
	if err != nil {
		return entity.AgentUpdateResult{}, err
	}
	if err := tx.Commit(); err != nil {
		return entity.AgentUpdateResult{}, err
	}

	return entity.AgentUpdateResult{
		Agent:            *updated,
		PlatformChanged:  platformChanged,
		ClearedSchedules: cleared,
	}, nil
}

// ActivateAgent 单事务将指定 Agent 置为全局唯一生效（is_active=1）；
// 若目标绑定平台与当前运行平台不同，同事务清理全部未执行 plugin_schedules 并迁移 active_platform 跟踪状态。
func (s *Storage) ActivateAgent(ctx context.Context, name string) (entity.AgentActivateResult, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return entity.AgentActivateResult{}, entity.ErrNotFound
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return entity.AgentActivateResult{}, err
	}
	defer tx.Rollback()

	target, err := queryAgentProfile(ctx, tx, sqlGetAgentProfile, name)
	if err != nil {
		return entity.AgentActivateResult{}, err
	}

	var prevActiveName string
	var prevActivePlatform string
	prevActive, prevErr := queryAgentProfile(ctx, tx, sqlGetActiveAgentProfile)
	if prevErr == nil {
		prevActiveName = prevActive.Name
		prevActivePlatform = prevActive.Platform
	} else if !errors.Is(prevErr, entity.ErrNotFound) {
		return entity.AgentActivateResult{}, prevErr
	}

	runtimeActivePlatform := lookupAnyActivePlatform(ctx, tx)
	prevEffectivePlatform := runtimeActivePlatform
	if prevEffectivePlatform == "" {
		prevEffectivePlatform = prevActivePlatform
	}
	if prevEffectivePlatform == "" {
		prevEffectivePlatform = entity.PlatformOneBot
	}

	platformChanged := target.Platform != prevEffectivePlatform
	var cleared int64
	if platformChanged {
		res, err := tx.ExecContext(ctx, sqlDeleteAllPluginSchedules)
		if err != nil {
			return entity.AgentActivateResult{}, err
		}
		cleared, err = res.RowsAffected()
		if err != nil {
			return entity.AgentActivateResult{}, err
		}
	}

	now := time.Now().Unix()
	if _, err := tx.ExecContext(ctx, sqlDeactivateAllAgents); err != nil {
		return entity.AgentActivateResult{}, err
	}
	if _, err := tx.ExecContext(ctx, sqlActivateAgentByName, now, name); err != nil {
		return entity.AgentActivateResult{}, err
	}

	if runtimeActivePlatform != "" {
		if _, err := tx.ExecContext(ctx, sqlUpsertAgentPlatform, name, target.Platform, runtimeActivePlatform, now); err != nil {
			return entity.AgentActivateResult{}, err
		}
		if _, err := tx.ExecContext(ctx, sqlClearOtherActivePlatforms, name); err != nil {
			return entity.AgentActivateResult{}, err
		}
	}

	activated, err := queryAgentProfile(ctx, tx, sqlGetAgentProfile, name)
	if err != nil {
		return entity.AgentActivateResult{}, err
	}
	if err := tx.Commit(); err != nil {
		return entity.AgentActivateResult{}, err
	}

	return entity.AgentActivateResult{
		Agent:            *activated,
		PrevActiveAgent:  prevActiveName,
		PrevPlatform:     prevEffectivePlatform,
		PlatformChanged:  platformChanged,
		ClearedSchedules: cleared,
	}, nil
}

// DeleteAgent 单事务删除指定非活跃 Agent 及其关联的 persona、agent_platform 记录；
// 当前活跃 Agent（is_active=1）禁止删除并返回 entity.ConflictError。
func (s *Storage) DeleteAgent(ctx context.Context, name string) error {
	name = strings.TrimSpace(name)
	if name == "" {
		return entity.ErrNotFound
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	existing, err := queryAgentProfile(ctx, tx, sqlGetAgentProfile, name)
	if err != nil {
		return err
	}
	if existing.IsActive {
		return entity.ConflictErrorf("当前生效的 Agent %q 禁止删除，请先切换其他 Agent", name)
	}

	if _, err := tx.ExecContext(ctx, sqlDeleteAgent, name); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, sqlDeletePersonaByAgent, name); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, sqlDeleteAgentPlatformByAgent, name); err != nil {
		return err
	}
	return tx.Commit()
}

// SeedLLMAndAgentIfEmpty 启动期在对应表为空时无感导入模型池、全局设置与默认 Agent。
// 对 persona 与 agent_platform 严格采用 INSERT OR IGNORE，确保老版本升级时已有自定义人设与平台绑定零覆盖。
func (s *Storage) SeedLLMAndAgentIfEmpty(ctx context.Context, seed entity.LLMAndAgentSeed) (entity.LLMAndAgentSeedResult, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return entity.LLMAndAgentSeedResult{}, err
	}
	defer tx.Rollback()

	var result entity.LLMAndAgentSeedResult
	now := time.Now().Unix()

	var modelCount int
	if err := tx.QueryRowContext(ctx, sqlCountLLMModels).Scan(&modelCount); err != nil {
		return entity.LLMAndAgentSeedResult{}, err
	}
	validModels := make([]entity.LLMModel, 0, len(seed.Models))
	for _, m := range seed.Models {
		norm, err := normalizeLLMModel(m)
		if err != nil {
			continue
		}
		if m.UpdatedAt <= 0 {
			norm.UpdatedAt = now
		}
		validModels = append(validModels, norm)
	}
	if modelCount == 0 && len(validModels) == 0 {
		return entity.LLMAndAgentSeedResult{}, nil
	}
	if modelCount == 0 {
		for _, norm := range validModels {
			if _, err := tx.ExecContext(ctx, sqlInsertLLMModel,
				norm.Name, norm.Provider, norm.BaseURL, norm.APIKey, norm.Model,
				nullFloat64(norm.Temperature), norm.MaxTokens, norm.UpdatedAt,
			); err != nil {
				return entity.LLMAndAgentSeedResult{}, err
			}
			result.SeededModels++
		}
	}

	var settingsCount int
	if err := tx.QueryRowContext(ctx, sqlCountLLMSettings).Scan(&settingsCount); err != nil {
		return entity.LLMAndAgentSeedResult{}, err
	}
	if settingsCount == 0 {
		normSettings, err := normalizeLLMSettings(seed.Settings)
		if err != nil {
			return entity.LLMAndAgentSeedResult{}, err
		}
		if seed.Settings.UpdatedAt <= 0 {
			normSettings.UpdatedAt = now
		}
		if _, err := tx.ExecContext(ctx, sqlUpsertLLMSettings,
			normSettings.TimeoutSeconds, normSettings.EmbeddingModel, normSettings.RecallMinSimilarity, normSettings.UpdatedAt,
		); err != nil {
			return entity.LLMAndAgentSeedResult{}, err
		}
		result.SeededSettings = true
	}

	var agentCount int
	if err := tx.QueryRowContext(ctx, sqlCountAgents).Scan(&agentCount); err != nil {
		return entity.LLMAndAgentSeedResult{}, err
	}
	if agentCount == 0 && strings.TrimSpace(seed.Agent.Name) != "" {
		normAgent, err := normalizeAgentProfile(seed.Agent)
		if err != nil {
			return entity.LLMAndAgentSeedResult{}, err
		}
		createdAt := normAgent.CreatedAt
		if createdAt <= 0 {
			createdAt = now
		}
		updatedAt := normAgent.UpdatedAt
		if updatedAt <= 0 {
			updatedAt = now
		}
		if _, err := tx.ExecContext(ctx, sqlInsertAgent,
			normAgent.Name, normAgent.Description, 1,
			normAgent.ChatModel, normAgent.VisionModel, nullFloat64(normAgent.Temperature), normAgent.MaxTokens,
			marshalToolsEnabled(normAgent.ToolsEnabled),
			normAgent.Prompt.FactsPerMember, normAgent.Prompt.JargonCap, normAgent.Prompt.DescribeRecentRounds, normAgent.Prompt.DescribePerTurnCap,
			createdAt, updatedAt,
		); err != nil {
			return entity.LLMAndAgentSeedResult{}, err
		}
		if _, err := tx.ExecContext(ctx, sqlSeedPersonaIfNotExists, normAgent.Name, normAgent.DisplayName, normAgent.SystemPrompt); err != nil {
			return entity.LLMAndAgentSeedResult{}, err
		}
		if _, err := tx.ExecContext(ctx, sqlSeedAgentPlatformIfNotExists, normAgent.Name, normAgent.Platform, updatedAt); err != nil {
			return entity.LLMAndAgentSeedResult{}, err
		}
		result.SeededAgent = true
	}

	if err := tx.Commit(); err != nil {
		return entity.LLMAndAgentSeedResult{}, err
	}
	return result, nil
}

// ──────────────────────────── 扫描与归一化辅助 ────────────────────────────

type rowScanner interface {
	Scan(dest ...any) error
}

func scanLLMModel(row *sql.Row) (*entity.LLMModel, error) {
	m, err := scanLLMModelRows(row)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, entity.ErrNotFound
		}
		return nil, err
	}
	return &m, nil
}

func scanLLMModelRows(s rowScanner) (entity.LLMModel, error) {
	var m entity.LLMModel
	var temp sql.NullFloat64
	if err := s.Scan(&m.Name, &m.Provider, &m.BaseURL, &m.APIKey, &m.Model, &temp, &m.MaxTokens, &m.UpdatedAt); err != nil {
		return entity.LLMModel{}, err
	}
	if temp.Valid {
		v := temp.Float64
		m.Temperature = &v
	}
	return m, nil
}

func queryAgentProfile(ctx context.Context, q rowQuerier, query string, args ...any) (*entity.AgentProfile, error) {
	ap, err := scanAgentProfile(q.QueryRowContext(ctx, query, args...))
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, entity.ErrNotFound
		}
		return nil, err
	}
	return &ap, nil
}

func scanAgentProfile(s rowScanner) (entity.AgentProfile, error) {
	var ap entity.AgentProfile
	var isActive int
	var temp sql.NullFloat64
	var toolsJSON string
	if err := s.Scan(
		&ap.Name, &ap.Description, &isActive,
		&ap.ChatModel, &ap.VisionModel, &temp, &ap.MaxTokens, &toolsJSON,
		&ap.Prompt.FactsPerMember, &ap.Prompt.JargonCap, &ap.Prompt.DescribeRecentRounds, &ap.Prompt.DescribePerTurnCap,
		&ap.CreatedAt, &ap.UpdatedAt,
		&ap.DisplayName, &ap.SystemPrompt, &ap.Platform, &ap.ActivePlatform,
	); err != nil {
		return entity.AgentProfile{}, err
	}
	ap.IsActive = isActive == 1
	if temp.Valid {
		v := temp.Float64
		ap.Temperature = &v
	}
	ap.ToolsEnabled = unmarshalToolsEnabled(toolsJSON)
	return ap, nil
}

func normalizeLLMModel(m entity.LLMModel) (entity.LLMModel, error) {
	name := strings.TrimSpace(m.Name)
	if name == "" {
		return entity.LLMModel{}, errors.New("sqlite: 模型名称不能为空")
	}
	model := strings.TrimSpace(m.Model)
	if model == "" {
		return entity.LLMModel{}, errors.New("sqlite: 模型标识 model 不能为空")
	}
	provider := strings.TrimSpace(m.Provider)
	if provider == "" {
		provider = config.DefaultLLMProvider
	}
	var temp *float64
	if m.Temperature != nil {
		if math.IsNaN(*m.Temperature) || math.IsInf(*m.Temperature, 0) {
			return entity.LLMModel{}, errors.New("sqlite: 模型 temperature 非法")
		}
		v := *m.Temperature
		temp = &v
	}
	maxTokens := m.MaxTokens
	if maxTokens < 0 {
		maxTokens = 0
	}
	updatedAt := m.UpdatedAt
	if updatedAt <= 0 {
		updatedAt = time.Now().Unix()
	}
	return entity.LLMModel{
		Name:        name,
		Provider:    provider,
		BaseURL:     strings.TrimSpace(m.BaseURL),
		APIKey:      strings.TrimSpace(m.APIKey),
		Model:       model,
		Temperature: temp,
		MaxTokens:   maxTokens,
		UpdatedAt:   updatedAt,
	}, nil
}

func normalizeLLMSettings(st entity.LLMSettings) (entity.LLMSettings, error) {
	timeout := st.TimeoutSeconds
	if timeout <= 0 {
		timeout = config.DefaultLLMTimeoutSeconds
	}
	sim := st.RecallMinSimilarity
	if math.IsNaN(sim) || math.IsInf(sim, 0) || sim < -1 || sim > 1 {
		return entity.LLMSettings{}, errors.New("sqlite: recall_min_similarity 必须在 [-1, 1] 之间")
	}
	updatedAt := st.UpdatedAt
	if updatedAt <= 0 {
		updatedAt = time.Now().Unix()
	}
	return entity.LLMSettings{
		TimeoutSeconds:      timeout,
		EmbeddingModel:      strings.TrimSpace(st.EmbeddingModel),
		RecallMinSimilarity: sim,
		UpdatedAt:           updatedAt,
	}, nil
}

func normalizeAgentProfile(ap entity.AgentProfile) (entity.AgentProfile, error) {
	name := strings.TrimSpace(ap.Name)
	if name == "" {
		return entity.AgentProfile{}, errors.New("sqlite: agent 名称不能为空")
	}
	displayName := strings.TrimSpace(ap.DisplayName)
	if displayName == "" {
		displayName = name
	}
	platform := strings.TrimSpace(ap.Platform)
	if platform == "" {
		platform = entity.PlatformOneBot
	}
	if !entity.IsSupportedPlatform(platform) {
		return entity.AgentProfile{}, fmt.Errorf("sqlite: 不支持的平台 %q", ap.Platform)
	}
	var temp *float64
	if ap.Temperature != nil {
		if math.IsNaN(*ap.Temperature) || math.IsInf(*ap.Temperature, 0) {
			return entity.AgentProfile{}, errors.New("sqlite: agent temperature 非法")
		}
		v := *ap.Temperature
		temp = &v
	}
	maxTokens := ap.MaxTokens
	if maxTokens < 0 {
		maxTokens = 0
	}
	prompt := normalizeAgentPromptConfig(ap.Prompt)
	tools := make([]string, 0, len(ap.ToolsEnabled))
	seen := make(map[string]struct{}, len(ap.ToolsEnabled))
	for _, t := range ap.ToolsEnabled {
		trimmed := strings.TrimSpace(t)
		if trimmed == "" {
			continue
		}
		if _, ok := seen[trimmed]; ok {
			continue
		}
		seen[trimmed] = struct{}{}
		tools = append(tools, trimmed)
	}

	return entity.AgentProfile{
		Name:           name,
		DisplayName:    displayName,
		Description:    strings.TrimSpace(ap.Description),
		SystemPrompt:   ap.SystemPrompt,
		IsActive:       ap.IsActive,
		Platform:       platform,
		ActivePlatform: strings.TrimSpace(ap.ActivePlatform),
		ChatModel:      strings.TrimSpace(ap.ChatModel),
		VisionModel:    strings.TrimSpace(ap.VisionModel),
		Temperature:    temp,
		MaxTokens:      maxTokens,
		ToolsEnabled:   tools,
		Prompt:         prompt,
		CreatedAt:      ap.CreatedAt,
		UpdatedAt:      ap.UpdatedAt,
	}, nil
}

func normalizeAgentPromptConfig(p entity.AgentPromptConfig) entity.AgentPromptConfig {
	if p.FactsPerMember <= 0 {
		p.FactsPerMember = config.DefaultFactsPerMember
	}
	if p.JargonCap <= 0 {
		p.JargonCap = config.DefaultJargonCap
	}
	if p.DescribeRecentRounds <= 0 {
		p.DescribeRecentRounds = config.DefaultDescribeRecentRounds
	}
	if p.DescribePerTurnCap <= 0 {
		p.DescribePerTurnCap = config.DefaultDescribePerTurnCap
	}
	return p
}

func marshalToolsEnabled(tools []string) string {
	if len(tools) == 0 {
		return "[]"
	}
	b, err := json.Marshal(tools)
	if err != nil {
		return "[]"
	}
	return string(b)
}

func unmarshalToolsEnabled(raw string) []string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return []string{}
	}
	var out []string
	if err := json.Unmarshal([]byte(trimmed), &out); err != nil || out == nil {
		return []string{}
	}
	return out
}

func nullFloat64(v *float64) sql.NullFloat64 {
	if v == nil {
		return sql.NullFloat64{}
	}
	return sql.NullFloat64{Float64: *v, Valid: true}
}

func boolToInt(v bool) int {
	if v {
		return 1
	}
	return 0
}
