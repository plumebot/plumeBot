package event

import (
	"context"

	"plumebot/internal/domain/entity"
	"plumebot/pkg/ahocorasick"
	"plumebot/pkg/logger"
)

type sensitiveWordFilter struct {
	matcher *ahocorasick.Matcher
}

func newSensitiveWordFilter(words []string) *sensitiveWordFilter {
	return &sensitiveWordFilter{matcher: ahocorasick.New(words)}
}

func sensitiveWordMiddleware(filter *sensitiveWordFilter) Middleware {
	return func(next Handler) Handler {
		return func(ctx context.Context, msg entity.Message) error {
			word, ok := filter.matcher.Find(msg.PlainText())
			if !ok {
				return next(ctx, msg)
			}
			logOutcome(ctx, msg, OutcomeSensitive, logger.S("word", word))
			return &entity.SensitiveWordError{Word: word}
		}
	}
}
