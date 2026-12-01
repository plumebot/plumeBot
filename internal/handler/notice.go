package handler

import (
	"context"

	"plumebot/internal/domain/entity"
	"plumebot/internal/service/event"
)

// NoticeHandler 将通知事件转发给 EventService。
type NoticeHandler struct {
	event *event.EventService
}

func NewNoticeHandler(svc *event.EventService) *NoticeHandler {
	return &NoticeHandler{event: svc}
}

func (h *NoticeHandler) Handle(ctx context.Context, evt entity.Event) error {
	return h.event.HandleNotice(ctx, evt)
}
