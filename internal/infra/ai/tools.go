package ai

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/cloudwego/eino/components/tool"

	"plumebot/internal/domain/entity"
)

// ToolsRegistry 管理可注入 Agent 的工具集合。
type ToolsRegistry struct {
	tools map[string]tool.BaseTool
}

func NewToolsRegistry() *ToolsRegistry {
	return &ToolsRegistry{tools: make(map[string]tool.BaseTool)}
}

// Register 注册工具，重名时返回错误。
func (r *ToolsRegistry) Register(name string, t tool.BaseTool) error {
	if _, ok := r.tools[name]; ok {
		return fmt.Errorf("工具 %q 已注册", name)
	}
	r.tools[name] = t
	return nil
}

// EnabledTools 按启用列表顺序返回去重后的工具切片。
func (r *ToolsRegistry) EnabledTools(enabled []string) ([]tool.BaseTool, error) {
	if len(enabled) == 0 {
		return nil, nil
	}

	seen := make(map[string]bool, len(enabled))
	out := make([]tool.BaseTool, 0, len(enabled))
	for _, name := range enabled {
		if seen[name] {
			continue
		}
		seen[name] = true

		t, ok := r.tools[name]
		if !ok {
			return nil, fmt.Errorf("工具 %q 未注册（已注册：%s）", name, registeredToolNames(r.tools))
		}
		out = append(out, t)
	}
	return out, nil
}

// Names 返回已注册工具名的排序列表。
func (r *ToolsRegistry) Names() []string {
	names := make([]string, 0, len(r.tools))
	for n := range r.tools {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}

// Descriptors 返回已注册工具的名称与描述列表。
func (r *ToolsRegistry) Descriptors(ctx context.Context) []entity.AvailableTool {
	names := r.Names()
	out := make([]entity.AvailableTool, 0, len(names))
	for _, name := range names {
		desc := ""
		if t := r.tools[name]; t != nil {
			if info, err := t.Info(ctx); err == nil && info != nil {
				desc = info.Desc
			}
		}
		out = append(out, entity.AvailableTool{
			Name:        name,
			Description: desc,
		})
	}
	return out
}

func registeredToolNames(m map[string]tool.BaseTool) string {
	names := make([]string, 0, len(m))
	for n := range m {
		names = append(names, n)
	}
	sort.Strings(names)
	return strings.Join(names, ", ")
}
