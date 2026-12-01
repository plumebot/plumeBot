package domain

import "context"

// Connector 抽象 IM 平台连接器实例，并支持主动发送场景的会话上下文构造。
type Connector interface {
	SessionContextProvider

	Platform() string
	SelfID() string
	Run(ctx context.Context) error
	Close() error
}
