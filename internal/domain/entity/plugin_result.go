package entity

import sdkentity "github.com/plumebot/plumebot-sdk/plugin"

// 插件协议返回类型别名与常量透传自 plumebot-sdk，保证宿主与插件 gob 类型名一致。
type (
	PluginResult   = sdkentity.PluginResult
	Reply          = sdkentity.Reply
	Segment        = sdkentity.Segment
	ImageRef       = sdkentity.ImageRef
	GroupAction    = sdkentity.GroupAction
	ScheduleOp     = sdkentity.ScheduleOp
	SegmentKind    = sdkentity.SegmentKind
	ImageSource    = sdkentity.ImageSource
	GroupOp        = sdkentity.GroupOp
	ScheduleOpKind = sdkentity.ScheduleOpKind
)

const (
	SegmentKindText  = sdkentity.SegmentKindText
	SegmentKindImage = sdkentity.SegmentKindImage
	SegmentKindFace  = sdkentity.SegmentKindFace
	SegmentKindAt    = sdkentity.SegmentKindAt

	ImageSourcePath   = sdkentity.ImageSourcePath
	ImageSourceURL    = sdkentity.ImageSourceURL
	ImageSourceBase64 = sdkentity.ImageSourceBase64

	GroupOpMute    = sdkentity.GroupOpMute
	GroupOpUnmute  = sdkentity.GroupOpUnmute
	GroupOpKick    = sdkentity.GroupOpKick
	GroupOpSetCard = sdkentity.GroupOpSetCard

	ScheduleOpCreate = sdkentity.ScheduleOpCreate
	ScheduleOpCancel = sdkentity.ScheduleOpCancel
)
