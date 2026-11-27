package entity

import sdkentity "github.com/plumebot/plumebot-sdk/plugin"

// 协议版本常量（透传 plumebot-sdk/plugin，用于宿主能力宣告与降级校验）。
const (
	ProtoV1      = sdkentity.ProtoV1
	ProtoV2      = sdkentity.ProtoV2
	ProtoCurrent = sdkentity.ProtoCurrent
)

// PluginRequest 是宿主 → 插件的一次命令/定时调用载荷（插件协议，见架构 §8.6）。
// 协议类型单一事实来源已迁至 plumebot-sdk（方案 A：方便第三方独立编写插件，
// 不依赖宿主 internal）；本处为类型别名，宿主业务代码继续经 entity 引用，
// gob 序列化类型名与插件侧一致。
type PluginRequest = sdkentity.PluginRequest

// TriggerKind 是插件调用的触发来源（command / schedule）。
type TriggerKind = sdkentity.TriggerKind

const (
	TriggerCommand  = sdkentity.TriggerCommand
	TriggerSchedule = sdkentity.TriggerSchedule
)
