// Package base64util 提供兼容无填充格式的 base64 解码工具。
package base64util

import "encoding/base64"

// Decode 解码 base64 字符串，兼容标准填充和无填充格式。
func Decode(s string) ([]byte, error) {
	if b, err := base64.StdEncoding.DecodeString(s); err == nil {
		return b, nil
	}
	return base64.RawStdEncoding.DecodeString(s)
}
