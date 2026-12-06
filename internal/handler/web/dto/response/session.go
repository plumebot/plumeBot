package response

type SessionOverview struct {
	Key         string `json:"key"`
	DisplayName string `json:"display_name"`
	Remark      string `json:"remark"`
	Count       int    `json:"count"`
	LastTS      int64  `json:"last_ts"`
	LastRender  string `json:"last_render"`
}

type SessionMessage struct {
	MessageID string `json:"message_id"`
	Sender    string `json:"sender"`
	SendAt    int64  `json:"send_at"` // Unix 秒
	Self      bool   `json:"is_self"`
	Render    string `json:"render"`
}

type SessionSummary struct {
	Text      string   `json:"text"`
	Keywords  []string `json:"keywords,omitempty"`
	Decisions []string `json:"decisions,omitempty"`
	CreatedAt int64    `json:"created_at"` // Unix 秒
}

type SessionWindow struct {
	Items     []SessionMessage `json:"items"`
	Summaries []SessionSummary `json:"summaries"`
}
