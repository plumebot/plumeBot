package entity

import sdkentity "github.com/plumebot/plumebot-sdk/plugin"

// 插件协议返回类型别名与常量透传自 plumebot-sdk，保证宿主与插件 gob 类型名一致。
type (
	PluginResult           = sdkentity.PluginResult
	Reply                  = sdkentity.Reply
	Segment                = sdkentity.Segment
	ImageRef               = sdkentity.ImageRef
	MarkdownPayload        = sdkentity.MarkdownPayload
	MarkdownParam          = sdkentity.MarkdownParam
	KeyboardPayload        = sdkentity.KeyboardPayload
	KeyboardRow            = sdkentity.KeyboardRow
	KeyboardButton         = sdkentity.KeyboardButton
	KeyboardButtonStyle    = sdkentity.KeyboardButtonStyle
	KeyboardAction         = sdkentity.KeyboardAction
	KeyboardActionType     = sdkentity.KeyboardActionType
	KeyboardPermission     = sdkentity.KeyboardPermission
	KeyboardPermissionType = sdkentity.KeyboardPermissionType
	GroupAction            = sdkentity.GroupAction
	ScheduleOp             = sdkentity.ScheduleOp
	SegmentKind            = sdkentity.SegmentKind
	ImageSource            = sdkentity.ImageSource
	GroupOp                = sdkentity.GroupOp
	ScheduleOpKind         = sdkentity.ScheduleOpKind
)

const (
	SegmentKindText     = sdkentity.SegmentKindText
	SegmentKindImage    = sdkentity.SegmentKindImage
	SegmentKindFace     = sdkentity.SegmentKindFace
	SegmentKindAt       = sdkentity.SegmentKindAt
	SegmentKindMarkdown = sdkentity.SegmentKindMarkdown

	KeyboardStyleGray = sdkentity.KeyboardStyleGray
	KeyboardStyleBlue = sdkentity.KeyboardStyleBlue

	KeyboardActionLink     = sdkentity.KeyboardActionLink
	KeyboardActionCallback = sdkentity.KeyboardActionCallback
	KeyboardActionCommand  = sdkentity.KeyboardActionCommand

	KeyboardPermissionSpecifyUsers = sdkentity.KeyboardPermissionSpecifyUsers
	KeyboardPermissionManagers     = sdkentity.KeyboardPermissionManagers
	KeyboardPermissionAll          = sdkentity.KeyboardPermissionAll
	KeyboardPermissionSpecifyRoles = sdkentity.KeyboardPermissionSpecifyRoles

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
