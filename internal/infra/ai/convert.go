package ai

import (
	"fmt"

	"github.com/cloudwego/eino/schema"

	"plumebot/internal/domain/entity"
)

// ToSchema 将业务消息列表转换为 eino schema.Message 列表。
func ToSchema(msgs []entity.ChatMessage) ([]*schema.Message, error) {
	out := make([]*schema.Message, 0, len(msgs))
	for i, m := range msgs {
		if len(m.Parts) == 0 {
			continue
		}
		role, err := roleToSchema(m.Role)
		if err != nil {
			return nil, fmt.Errorf("消息 %d: %w", i, err)
		}

		if len(m.Parts) == 1 && m.Parts[0].Type == entity.PartTypeText {
			out = append(out, &schema.Message{Role: role, Content: m.Parts[0].Text})
			continue
		}

		// UserInputMultiContent 仅支持 user 角色。
		if m.Role != entity.RoleUser {
			return nil, fmt.Errorf("消息 %d: 非文本 part 仅支持 user 角色，当前 %q", i, m.Role)
		}
		parts := make([]schema.MessageInputPart, 0, len(m.Parts))
		for j, p := range m.Parts {
			part, err := partToSchema(p)
			if err != nil {
				return nil, fmt.Errorf("消息 %d part %d: %w", i, j, err)
			}
			parts = append(parts, part)
		}

		out = append(out, &schema.Message{Role: role, UserInputMultiContent: parts})
	}
	return out, nil
}

func roleToSchema(r entity.Role) (schema.RoleType, error) {
	switch r {
	case entity.RoleSystem:
		return schema.System, nil
	case entity.RoleUser:
		return schema.User, nil
	case entity.RoleAssistant:
		return schema.Assistant, nil
	default:
		return "", fmt.Errorf("未知角色 %q", r)
	}
}

func partToSchema(p entity.ContentPart) (schema.MessageInputPart, error) {
	switch p.Type {
	case entity.PartTypeText:
		return schema.MessageInputPart{Type: schema.ChatMessagePartTypeText, Text: p.Text}, nil

	case entity.PartTypeImage:
		common, err := partCommon(p)
		if err != nil {
			return schema.MessageInputPart{}, err
		}
		return schema.MessageInputPart{
			Type:  schema.ChatMessagePartTypeImageURL,
			Image: &schema.MessageInputImage{MessagePartCommon: common, Detail: schema.ImageURLDetailAuto},
		}, nil

	case entity.PartTypeAudio:
		common, err := partCommon(p)
		if err != nil {
			return schema.MessageInputPart{}, err
		}
		return schema.MessageInputPart{
			Type:  schema.ChatMessagePartTypeAudioURL,
			Audio: &schema.MessageInputAudio{MessagePartCommon: common},
		}, nil

	case entity.PartTypeVideo:
		common, err := partCommon(p)
		if err != nil {
			return schema.MessageInputPart{}, err
		}
		return schema.MessageInputPart{
			Type:  schema.ChatMessagePartTypeVideoURL,
			Video: &schema.MessageInputVideo{MessagePartCommon: common},
		}, nil

	case entity.PartTypeFile:
		common, err := partCommon(p)
		if err != nil {
			return schema.MessageInputPart{}, err
		}
		return schema.MessageInputPart{
			Type: schema.ChatMessagePartTypeFileURL,
			File: &schema.MessageInputFile{MessagePartCommon: common},
		}, nil

	case entity.PartTypeAt:
		// 入站 @ 标记兜底按纯文本透传。
		return schema.MessageInputPart{Type: schema.ChatMessagePartTypeText, Text: p.Text}, nil

	default:
		return schema.MessageInputPart{}, fmt.Errorf("未知 part 类型 %q", p.Type)
	}
}

func partCommon(p entity.ContentPart) (schema.MessagePartCommon, error) {
	if p.URL != "" && p.Base64 != "" {
		return schema.MessagePartCommon{}, fmt.Errorf("URL 与 Base64 不能同时设置")
	}
	if p.URL != "" {
		u := p.URL
		return schema.MessagePartCommon{URL: &u}, nil
	}
	if p.Base64 != "" {
		b := p.Base64
		return schema.MessagePartCommon{Base64Data: &b, MIMEType: p.MIMEType}, nil
	}
	return schema.MessagePartCommon{}, fmt.Errorf("URL 与 Base64 均为空")
}

// FromSchema 提取模型输出消息的文本内容。
func FromSchema(m *schema.Message) string {
	if m == nil {
		return ""
	}
	return m.Content
}
