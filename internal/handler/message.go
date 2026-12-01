package handler

import (
	"context"

	"plumebot/internal/domain/entity"
	"plumebot/internal/service/event"
)

// MessageHandler 将消息事件转发给 EventService。
type MessageHandler struct {
	event *event.EventService
}

func NewMessageHandler(svc *event.EventService) *MessageHandler {
	return &MessageHandler{event: svc}
}

func (h *MessageHandler) Handle(ctx context.Context, msg entity.Message) error {
	return h.event.HandleMessage(ctx, msg)
}
