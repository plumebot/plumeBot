package request

type TriggerUpdate struct {
	Tag      string `json:"tag"`
	UseProxy *bool  `json:"use_proxy,omitempty"`
}
