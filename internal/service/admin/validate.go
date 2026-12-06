package admin

import (
	"strings"
	"time"
	"unicode/utf8"

	"plumebot/internal/domain/entity"
)

const (
	minPasswordLen     = 8
	maxSystemPromptLen = 20000
	maxJargonLen       = 100
	maxJargonPerGroup  = 500
	maxFactLen         = 500
	maxProfileItems    = 50
	maxRemarkLen       = 64
)

const (
	modeMention = "mention"
	modeAuto    = "auto"
)

func validateAuthInput(username, password string) error {
	if strings.TrimSpace(username) == "" {
		return entity.ValidationErrorf("用户名不能为空")
	}
	return validatePassword(password)
}

func validatePassword(password string) error {
	if utf8.RuneCountInString(password) < minPasswordLen {
		return entity.ValidationErrorf("密码至少 %d 位", minPasswordLen)
	}
	return nil
}

func validateRemark(remark string) error {
	if utf8.RuneCountInString(strings.TrimSpace(remark)) > maxRemarkLen {
		return entity.ValidationErrorf("备注名超过上限 %d 字符", maxRemarkLen)
	}
	return nil
}

func validateGroupConfig(c *entity.GroupConfig) error {
	if strings.TrimSpace(c.GroupID) == "" {
		return entity.ValidationErrorf("group_id 不能为空")
	}
	if c.Mode != modeMention && c.Mode != modeAuto {
		return entity.ValidationErrorf("mode 只能是 mention 或 auto")
	}
	if c.GroupMgmtEnabled != 0 && c.GroupMgmtEnabled != 1 {
		return entity.ValidationErrorf("group_mgmt_enabled 只能是 0 或 1")
	}
	for _, p := range []struct {
		name  string
		value int
	}{
		{"energy_max", c.EnergyMax}, {"energy_cost", c.EnergyCost}, {"energy_recover", c.EnergyRecover},
		{"energy_threshold", c.EnergyThreshold}, {"cooldown_seconds", c.CooldownSeconds},
		{"consecutive_limit", c.ConsecutiveLimit}, {"rest_seconds", c.RestSeconds},
		{"short_message_chars", c.ShortMessageChars},
	} {
		if p.value < 0 {
			return entity.ValidationErrorf("%s 不能为负数", p.name)
		}
	}
	if err := validateHM(c.QuietHoursStart); err != nil {
		return err
	}
	return validateHM(c.QuietHoursEnd)
}

func validatePersona(p *entity.Persona) error {
	if strings.TrimSpace(p.Agent) == "" {
		return entity.ValidationErrorf("agent 不能为空")
	}
	n := utf8.RuneCountInString(p.SystemPrompt)
	if n == 0 {
		return entity.ValidationErrorf("system_prompt 不能为空")
	}
	if n > maxSystemPromptLen {
		return entity.ValidationErrorf("system_prompt 超过上限 %d 字符", maxSystemPromptLen)
	}
	return nil
}

func validateGroupProfile(p *entity.GroupProfile) error {
	if strings.TrimSpace(p.GroupID) == "" {
		return entity.ValidationErrorf("group_id 不能为空")
	}
	p.Topics = sanitizeStrings(p.Topics)
	p.Rules = sanitizeStrings(p.Rules)
	p.Atmosphere = sanitizeStrings(p.Atmosphere)
	if len(p.Topics) > maxProfileItems || len(p.Rules) > maxProfileItems || len(p.Atmosphere) > maxProfileItems {
		return entity.ValidationErrorf("topics/rules/atmosphere 条数不能超过 %d", maxProfileItems)
	}
	return nil
}

func validateJargon(jargon string) error {
	if strings.TrimSpace(jargon) == "" {
		return entity.ValidationErrorf("黑话内容不能为空")
	}
	if utf8.RuneCountInString(jargon) > maxJargonLen {
		return entity.ValidationErrorf("黑话超过上限 %d 字符", maxJargonLen)
	}
	return nil
}

func validateMemberFact(userID, fact string) error {
	if strings.TrimSpace(userID) == "" {
		return entity.ValidationErrorf("user_id 不能为空")
	}
	if strings.TrimSpace(fact) == "" {
		return entity.ValidationErrorf("事实内容不能为空")
	}
	if utf8.RuneCountInString(fact) > maxFactLen {
		return entity.ValidationErrorf("事实超过上限 %d 字符", maxFactLen)
	}
	return nil
}

func validateHM(s string) error {
	if s == "" {
		return nil
	}
	if _, err := time.Parse("15:04", s); err != nil {
		return entity.ValidationErrorf("时间需按 HH:MM 格式（如 23:00）")
	}
	return nil
}

func sanitizeStrings(items []string) []string {
	out := items[:0]
	for _, it := range items {
		if it = strings.TrimSpace(it); it != "" {
			out = append(out, it)
		}
	}
	return out
}