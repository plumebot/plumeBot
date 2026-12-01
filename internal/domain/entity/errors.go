package entity

import (
	"errors"
	"fmt"
)

var (
	ErrNotFound            = errors.New("not found")
	ErrConflict            = errors.New("conflict")
	ErrClosed              = errors.New("closed")
	ErrRateLimited         = errors.New("rate limited")
	ErrSensitiveWord       = errors.New("sensitive word")
	ErrAlreadyRegistered   = errors.New("already registered")
	ErrInvalidCredentials  = errors.New("invalid credentials")
	ErrWrongOldPassword    = errors.New("wrong old password")
	ErrUpdateDisabled      = errors.New("update disabled")
	ErrUpdateInProgress    = errors.New("update in progress")
	ErrNoUpgradeAvailable  = errors.New("no upgrade available")
	ErrChecksumMismatch    = errors.New("checksum mismatch")
	ErrUpstreamUnavailable = errors.New("upstream unavailable")
	ErrScheduleLimit       = errors.New("schedule limit exceeded")
)

// SensitiveWordError 携带命中的敏感词，可经 errors.Is 匹配 ErrSensitiveWord。
type SensitiveWordError struct {
	Word string
}

func (e *SensitiveWordError) Error() string {
	return "sensitive word: " + e.Word
}

func (e *SensitiveWordError) Unwrap() error {
	return ErrSensitiveWord
}

// ValidationError 表示管理面参数校验失败。
type ValidationError struct {
	msg string
}

func (e *ValidationError) Error() string { return e.msg }

func ValidationErrorf(format string, args ...any) error {
	return &ValidationError{msg: fmt.Sprintf(format, args...)}
}

// ConflictError 携带具体冲突原因，可经 errors.Is 匹配 ErrConflict。
type ConflictError struct {
	msg string
}

func (e *ConflictError) Error() string { return e.msg }

func (e *ConflictError) Unwrap() error { return ErrConflict }

func ConflictErrorf(format string, args ...any) error {
	return &ConflictError{msg: fmt.Sprintf(format, args...)}
}
