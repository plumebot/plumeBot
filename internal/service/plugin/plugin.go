package plugin

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"plumebot/internal/domain"
	"plumebot/internal/domain/entity"
	"plumebot/pkg/logger"
)

// PluginClient 抽象单个插件进程句柄。
type PluginClient interface {
	domain.Plugin
	Close()
}

// ClientFactory 按可执行路径创建插件客户端。
type ClientFactory func(exePath string) (PluginClient, error)

type metadata struct {
	Name        string   `json:"name"`
	Path        string   `json:"path"`
	Commands    []string `json:"commands"`
	Description string   `json:"description"`
}

type handle struct {
	plugin      PluginClient
	name        string
	description string
	commands    []string
}

// PluginService 负责插件发现、命令路由与定时回调。
type PluginService struct {
	factory  ClientFactory
	commands map[string]*handle
	byName   map[string]*handle
	handles  []*handle
}

func NewPluginService(factory ClientFactory) *PluginService {
	return &PluginService{
		factory:  factory,
		commands: make(map[string]*handle),
		byName:   make(map[string]*handle),
	}
}

// Discover 扫描插件目录并拉起插件进程，单个加载失败时告警跳过。
func (s *PluginService) Discover(rootDir string) error {
	entries, err := os.ReadDir(rootDir)
	if err != nil {
		if os.IsNotExist(err) {
			logger.Info("插件目录不存在，跳过", logger.S("dir", rootDir))
			return nil
		}
		return fmt.Errorf("扫描插件目录 %s: %w", rootDir, err)
	}
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		if err := s.loadPlugin(filepath.Join(rootDir, e.Name())); err != nil {
			logger.Warn("插件加载失败，已跳过", logger.S("dir", e.Name()), logger.Err(err))
		}
	}
	return nil
}

func (s *PluginService) loadPlugin(dir string) error {
	metaPath := filepath.Join(dir, "plugin.json")
	b, err := os.ReadFile(metaPath)
	if err != nil {
		return fmt.Errorf("读取 %s: %w", metaPath, err)
	}
	var meta metadata
	if err := json.Unmarshal(b, &meta); err != nil {
		return fmt.Errorf("解析 %s: %w", metaPath, err)
	}
	if meta.Name == "" || meta.Path == "" || len(meta.Commands) == 0 {
		return fmt.Errorf("%s: plugin.json 缺少 name/path/commands", metaPath)
	}

	exePath := meta.Path
	if !filepath.IsAbs(exePath) {
		exePath = filepath.Join(dir, meta.Path)
	}
	client, err := s.factory(exePath)
	if err != nil {
		return fmt.Errorf("拉起插件 %s: %w", meta.Name, err)
	}

	h := &handle{
		plugin:      client,
		name:        meta.Name,
		description: meta.Description,
		commands:    meta.Commands,
	}
	s.handles = append(s.handles, h)
	if _, exists := s.byName[meta.Name]; exists {
		logger.Warn("插件名重复，首个生效", logger.S("name", meta.Name))
	} else {
		s.byName[meta.Name] = h
	}
	for _, cmd := range meta.Commands {
		if _, exists := s.commands[cmd]; exists {
			logger.Warn("插件命令重复，首个生效", logger.S("command", cmd), logger.S("plugin", meta.Name))
			continue
		}
		s.commands[cmd] = h
	}
	logger.Info("插件已加载",
		logger.S("name", meta.Name),
		logger.S("exe", exePath),
		logger.S("commands", strings.Join(meta.Commands, ",")),
	)
	return nil
}

func (s *PluginService) Dispatch(ctx context.Context, req entity.PluginRequest) (entity.PluginResult, error) {
	_, res, err := s.DispatchCommand(ctx, req)
	return res, err
}

// DispatchCommand 按命令路由到对应插件执行并校验协议版本。
func (s *PluginService) DispatchCommand(ctx context.Context, req entity.PluginRequest) (string, entity.PluginResult, error) {
	h, ok := s.commands[req.Command]
	if !ok {
		return "", entity.PluginResult{}, entity.ErrNotFound
	}
	res, err := h.plugin.Execute(ctx, req)
	if err != nil {
		return h.name, entity.PluginResult{}, err
	}
	if err := entity.ValidateForProto(res, req.Proto); err != nil {
		return h.name, entity.PluginResult{}, err
	}
	return h.name, res, nil
}

// ExecuteSchedule 按插件名执行定时计划回调。
func (s *PluginService) ExecuteSchedule(ctx context.Context, pluginName string, req entity.PluginRequest) (entity.PluginResult, error) {
	h, ok := s.byName[pluginName]
	if !ok {
		return entity.PluginResult{}, entity.ErrNotFound
	}
	res, err := h.plugin.Execute(ctx, req)
	if err != nil {
		return entity.PluginResult{}, err
	}
	if err := entity.ValidateForProto(res, req.Proto); err != nil {
		return entity.PluginResult{}, err
	}
	return res, nil
}

func (s *PluginService) Close() {
	for _, h := range s.handles {
		h.plugin.Close()
	}
}

// Help 处理内置 /help 命令，返回插件列表或指定插件用法。
func (s *PluginService) Help(ctx context.Context, req entity.PluginRequest) string {
	if len(req.Args) == 0 {
		return s.listPluginsHelp()
	}
	h := s.lookupPlugin(req.Args[0])
	if h == nil {
		return "未找到插件：" + req.Args[0]
	}
	if txt := s.pluginHelp(ctx, h, req); txt != "" {
		return txt
	}
	return s.pluginInfoText(h)
}

func (s *PluginService) listPluginsHelp() string {
	var sb strings.Builder
	sb.WriteString("可用插件：")
	if len(s.handles) == 0 {
		sb.WriteString("\n（暂无插件）")
		return sb.String()
	}
	for _, h := range s.handles {
		sb.WriteString("\n- ")
		sb.WriteString(h.name)
		if h.description != "" {
			sb.WriteString("：")
			sb.WriteString(h.description)
		}
	}
	return sb.String()
}

func (s *PluginService) lookupPlugin(name string) *handle {
	if h, ok := s.byName[name]; ok {
		return h
	}
	for n, h := range s.byName {
		if strings.EqualFold(n, name) {
			return h
		}
	}
	return s.commands[name]
}

func (s *PluginService) pluginHelp(ctx context.Context, h *handle, req entity.PluginRequest) string {
	helpReq := entity.PluginRequest{
		Proto:     req.Proto,
		Command:   "help",
		Args:      req.Args[1:],
		Session:   req.Session,
		MessageID: req.MessageID,
		Trigger:   entity.TriggerCommand,
	}
	res, err := h.plugin.Execute(ctx, helpReq)
	if err != nil {
		return ""
	}
	return replyPlainText(res.Reply)
}

func (s *PluginService) pluginInfoText(h *handle) string {
	var sb strings.Builder
	sb.WriteString(h.name)
	if h.description != "" {
		sb.WriteString("：")
		sb.WriteString(h.description)
	}
	if len(h.commands) > 0 {
		sb.WriteString("\n命令：")
		for i, cmd := range h.commands {
			if i > 0 {
				sb.WriteString(" / ")
			}
			sb.WriteString("/")
			sb.WriteString(cmd)
		}
	}
	return sb.String()
}

func replyPlainText(r *entity.Reply) string {
	if r == nil {
		return ""
	}
	var sb strings.Builder
	for _, seg := range r.Segments {
		switch seg.Kind {
		case entity.SegmentKindText:
			sb.WriteString(seg.Text)
		case entity.SegmentKindMarkdown:
			if seg.Markdown == nil {
				continue
			}
			if strings.TrimSpace(seg.Markdown.FallbackText) != "" {
				sb.WriteString(seg.Markdown.FallbackText)
			} else if strings.TrimSpace(seg.Markdown.Content) != "" {
				sb.WriteString(seg.Markdown.Content)
			}
		}
	}
	return sb.String()
}
