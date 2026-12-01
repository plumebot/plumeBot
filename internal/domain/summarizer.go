package domain

import "context"

// Summarizer 执行单次原始模型调用，将对话历史压缩为摘要文本。
type Summarizer interface {
	Summarize(ctx context.Context, system string, user string) (string, error)
}
