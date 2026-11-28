package domain

import "context"

// Connector 抽象一个 IM 平台连接器实例（一个生效 Agent 绑定一个连接器）。
// 内嵌 SessionContextProvider，供 PluginScheduler 在无入站事件时构造主动发送上下文。
type Connector interface {
	SessionContextProvider

	// Platform 返回平台唯一标识（如 "onebot" | "qqbot"）。
	Platform() string

	// SelfID 返回注入业务层（EventService / MemoryService）的 bot 自身标识，
	// 用于窗口内 assistant 角色映射与 bot 回复 UserID 落库。
	SelfID() string

	// Run 启动连接器并阻塞运行事件循环，直到 ctx 被取消或遇到不可恢复的致命错误。
	Run(ctx context.Context) error

	// Close 幂等释放底层连接与私有资源（如 WebSocket 连接、私有 idmap 库等）。
	Close() error
}
