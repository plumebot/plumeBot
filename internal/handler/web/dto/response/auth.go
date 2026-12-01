package response

type Auth struct {
	Token     string `json:"token"`
	TokenType string `json:"token_type"`
	ExpiresAt int64  `json:"expires_at"`
}

type Me struct {
	Username string `json:"username"`
}

type Status struct {
	Registered bool `json:"registered"`
}
