package response

// 业务状态码，0 表示成功，4001~5000 表示失败。
const (
	CodeOK           = 0
	CodeBadRequest   = 4001
	CodeUnauthorized = 4011
	CodeForbidden    = 4031
	CodeNotFound     = 4041
	CodeConflict     = 4091
	CodeInternal     = 5000
)

// Envelope 是管理端 API 的统一响应包络。
type Envelope struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    any    `json:"data"`
}
