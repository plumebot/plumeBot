package entity

import sdkentity "github.com/plumebot/plumebot-sdk/plugin"

const (
	ProtoV1      = sdkentity.ProtoV1
	ProtoV2      = sdkentity.ProtoV2
	ProtoV3      = sdkentity.ProtoV3
	ProtoCurrent = sdkentity.ProtoCurrent
)

// PluginRequest 为 plumebot-sdk 插件调用请求的类型别名。
type PluginRequest = sdkentity.PluginRequest

type TriggerKind = sdkentity.TriggerKind

const (
	TriggerCommand  = sdkentity.TriggerCommand
	TriggerSchedule = sdkentity.TriggerSchedule
)
