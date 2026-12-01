package entity

import sdkentity "github.com/plumebot/plumebot-sdk/plugin"

// ValidatePluginResult 校验插件返回结果中的枚举和必填字段。
func ValidatePluginResult(r PluginResult) error {
	return sdkentity.ValidatePluginResult(r)
}

// ValidateForProto 按协议版本校验插件返回结果的能力范围。
func ValidateForProto(r PluginResult, proto int) error {
	return sdkentity.ValidateForProto(r, proto)
}
