package request

// TriggerUpdate 触发异步系统更新的请求体（POST /api/v1/system/update）。
type TriggerUpdate struct {
	Tag string `json:"tag"`
}
