package entity

// Jargon 表示群黑话条目及其审核状态。
type Jargon struct {
	GroupID string
	Jargon  string
	Status  string // pending / confirmed
}
