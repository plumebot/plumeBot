package domain

import (
	"context"

	"plumebot/internal/domain/entity"
)

// MediaDescriber 为多模态内容生成文本描述。
type MediaDescriber interface {
	Describe(ctx context.Context, part entity.ContentPart) (string, error)
}
