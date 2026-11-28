package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"plumebot/pkg/logger"
)

// UpdatePendingInfo 记录触发更新补全的重启元数据，写入 data/.update_pending。
type UpdatePendingInfo struct {
	FromVersion string `json:"from_version"`
	ToVersion   string `json:"to_version"`
	UpdatedAt   string `json:"updated_at"`
}

// requiredAfterUpdateKeys 定义更新后首次启动需要确保存在于 config.yaml 中的必要键路径。
// 未列入此表的可选字段不强行写入磁盘，继续由消费方使用默认常量兜底。
var requiredAfterUpdateKeys = [][]string{
	{"bot", "platform"},
	{"qqbot", "app_id"},
	{"qqbot", "client_secret"},
	{"qqbot", "sandbox"},
	{"update", "enabled"},
	{"update", "repo"},
	{"update", "proxy_url"},
	{"update", "mirrors"},
	{"update", "allow_prerelease"},
}

// UpdatePendingPath 返回数据目录下更新待补全标记文件的完整路径。
func UpdatePendingPath(dataDir string) string {
	return filepath.Join(dataDir, UpdatePendingFile)
}

// WriteUpdatePending 在数据目录原子写入更新标记，指示下次启动执行 config.yaml 按需补全。
func WriteUpdatePending(dataDir, fromVersion, toVersion string) error {
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		return fmt.Errorf("创建数据目录失败: %w", err)
	}
	info := UpdatePendingInfo{
		FromVersion: fromVersion,
		ToVersion:   toVersion,
		UpdatedAt:   time.Now().UTC().Format(time.RFC3339),
	}
	data, err := json.Marshal(info)
	if err != nil {
		return err
	}
	target := UpdatePendingPath(dataDir)
	tmp := target + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return fmt.Errorf("写入更新标记临时文件失败: %w", err)
	}
	if err := os.Rename(tmp, target); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("写入更新标记失败: %w", err)
	}
	return nil
}

// LoadWithUpdateCheck 在启动阶段加载配置：
//   - 若不存在更新标记 data/.update_pending（常规启动），绝不修改已存在的 config.yaml；
//   - 若存在更新标记（更新后首次启动），先用 yaml.v3 AST 无损补全缺失必要字段，
//     加载成功后清理标记文件；若配置语法损坏或校验失败则保留标记以便修复后重试。
func LoadWithUpdateCheck(path, dataDir string) (*Config, error) {
	markerPath := UpdatePendingPath(dataDir)
	_, statErr := os.Stat(markerPath)
	markerExists := statErr == nil
	if statErr != nil && !os.IsNotExist(statErr) {
		return nil, fmt.Errorf("检查更新标记失败: %w", statErr)
	}

	if markerExists {
		added, err := EnsureUpdatedConfig(path, markerPath)
		if err != nil {
			return nil, err
		}
		if len(added) > 0 {
			logger.Info("检测到更新后首次启动，已按需补全配置字段",
				logger.S("path", path),
				logger.S("added_keys", strings.Join(added, ",")))
		}
	}

	cfg, err := Load(path)
	if err != nil {
		return nil, err
	}

	if markerExists {
		if err := os.Remove(markerPath); err != nil && !os.IsNotExist(err) {
			logger.Warn("清理更新标记失败", logger.S("path", markerPath), logger.Err(err))
		} else {
			logger.Info("已完成更新后配置检查并清理更新标记", logger.S("marker", markerPath))
		}
	}
	return cfg, nil
}

// EnsureUpdatedConfig 仅在 markerPath 存在且 configPath 已存在时，扫描 configPath 的 YAML AST，
// 把 requiredAfterUpdateKeys 中完全缺失的必要键从嵌入模板无损拷贝补充到文件中。
// 全程不触碰环境变量覆盖、不改动已有值/注释/数组，损坏文件报错且不覆写。
func EnsureUpdatedConfig(configPath, markerPath string) ([]string, error) {
	if _, err := os.Stat(markerPath); errors.Is(err, os.ErrNotExist) {
		return nil, nil
	} else if err != nil {
		return nil, fmt.Errorf("读取更新标记失败: %w", err)
	}

	info, err := os.Stat(configPath)
	if errors.Is(err, os.ErrNotExist) {
		// 文件尚不存在时交由后续 Load 写入完整默认模板。
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("读取配置文件状态失败: %w", err)
	}
	if info.IsDir() {
		return nil, fmt.Errorf("%s 是目录而非配置文件", configPath)
	}

	raw, err := os.ReadFile(configPath)
	if err != nil {
		return nil, fmt.Errorf("读取配置文件失败: %w", err)
	}
	newBytes, added, err := simulateRequiredKeysAST(raw, requiredAfterUpdateKeys)
	if err != nil {
		return nil, err
	}
	if len(added) == 0 {
		return nil, nil
	}

	mode := info.Mode().Perm()
	if mode == 0 {
		mode = 0o644
	}
	if err := backupAndWriteConfig(configPath, raw, newBytes, mode); err != nil {
		return nil, err
	}
	return added, nil
}

// simulateRequiredKeysAST 在内存中执行 YAML AST 校验与缺失必要键的只读模拟补全（绝不写盘）。
func simulateRequiredKeysAST(raw []byte, requiredKeys [][]string) ([]byte, []string, error) {
	userDoc, err := parseYAMLMappingDocument(raw)
	if err != nil {
		return nil, nil, err
	}
	if len(requiredKeys) == 0 {
		return raw, nil, nil
	}

	defaultDoc, err := parseYAMLMappingDocument(defaultConfigYAML)
	if err != nil {
		return nil, nil, fmt.Errorf("解析内置默认配置模板失败: %w", err)
	}

	userRoot := userDoc.Content[0]
	defaultRoot := defaultDoc.Content[0]

	var added []string
	for _, keyPath := range requiredKeys {
		insertedPath, err := ensureKeyPath(userRoot, defaultRoot, keyPath)
		if err != nil {
			return nil, nil, err
		}
		if insertedPath != "" {
			added = append(added, insertedPath)
		}
	}

	if len(added) == 0 {
		return raw, nil, nil
	}

	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(userDoc); err != nil {
		_ = enc.Close()
		return nil, nil, fmt.Errorf("序列化补全后的配置失败: %w", err)
	}
	if err := enc.Close(); err != nil {
		return nil, nil, fmt.Errorf("关闭 YAML 编码器失败: %w", err)
	}
	return buf.Bytes(), added, nil
}

// parseYAMLMappingDocument 校验 YAML 语法（含重复键检查）并确保顶层为 MappingNode。
func parseYAMLMappingDocument(raw []byte) (*yaml.Node, error) {
	if len(bytes.TrimSpace(raw)) == 0 {
		return nil, fmt.Errorf("配置文件为空或不包含有效 YAML 映射")
	}

	var strictMap map[string]any
	if err := yaml.Unmarshal(raw, &strictMap); err != nil {
		return nil, fmt.Errorf("YAML 格式错误: %w", err)
	}

	var doc yaml.Node
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		return nil, fmt.Errorf("YAML AST 解析失败: %w", err)
	}
	if doc.Kind != yaml.DocumentNode || len(doc.Content) == 0 {
		return nil, fmt.Errorf("配置文件缺少有效的 YAML 文档根节点")
	}
	if doc.Content[0].Kind != yaml.MappingNode {
		return nil, fmt.Errorf("配置顶层必须为 YAML 映射对象（第 %d 行）", doc.Content[0].Line)
	}
	return &doc, nil
}

// ensureKeyPath 检查 path 是否存在于 userRoot；若某级缺失则从 defaultRoot 深拷贝该节点树并插入，
// 返回实际补入的键路径（已存在则返回空串）。
func ensureKeyPath(userMap, defaultMap *yaml.Node, path []string) (string, error) {
	curUser := userMap
	curDefault := defaultMap

	for i, key := range path {
		_, defVal := findMappingEntry(curDefault, key)
		if defVal == nil {
			return "", fmt.Errorf("默认配置模板缺少必要键 %s", strings.Join(path[:i+1], "."))
		}

		_, userVal := findMappingEntry(curUser, key)
		if userVal == nil {
			defKey, _ := findMappingEntry(curDefault, key)
			curUser.Content = append(curUser.Content, cloneYAMLNode(defKey), cloneYAMLNode(defVal))
			return strings.Join(path[:i+1], "."), nil
		}

		// 到达叶子键且已存在：保留用户配置，不做更改。
		if i == len(path)-1 {
			return "", nil
		}

		if userVal.Kind != yaml.MappingNode {
			return "", fmt.Errorf("配置项 %s 类型错误：期望映射对象（第 %d 行）",
				strings.Join(path[:i+1], "."), userVal.Line)
		}
		if defVal.Kind != yaml.MappingNode {
			return "", fmt.Errorf("默认配置模板 %s 类型异常：期望映射对象", strings.Join(path[:i+1], "."))
		}
		curUser = userVal
		curDefault = defVal
	}
	return "", nil
}

func findMappingEntry(mapping *yaml.Node, key string) (*yaml.Node, *yaml.Node) {
	if mapping == nil || mapping.Kind != yaml.MappingNode {
		return nil, nil
	}
	for i := 0; i+1 < len(mapping.Content); i += 2 {
		k := mapping.Content[i]
		v := mapping.Content[i+1]
		if k.Value == key {
			return k, v
		}
	}
	return nil, nil
}

func cloneYAMLNode(n *yaml.Node) *yaml.Node {
	if n == nil {
		return nil
	}
	cp := *n
	if len(n.Content) > 0 {
		cp.Content = make([]*yaml.Node, len(n.Content))
		for i, child := range n.Content {
			cp.Content[i] = cloneYAMLNode(child)
		}
	}
	return &cp
}

func backupAndWriteConfig(configPath string, oldBytes, newBytes []byte, mode os.FileMode) error {
	bakPath := configPath + ".bak"
	if err := os.WriteFile(bakPath, oldBytes, mode); err != nil {
		return fmt.Errorf("写入配置备份 %s 失败: %w", bakPath, err)
	}

	tmpPath := configPath + ".tmp"
	if err := os.WriteFile(tmpPath, newBytes, mode); err != nil {
		return fmt.Errorf("写入配置临时文件 %s 失败: %w", tmpPath, err)
	}
	if err := os.Rename(tmpPath, configPath); err != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("替换配置文件 %s 失败: %w", configPath, err)
	}
	return nil
}
