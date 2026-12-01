package entity

// AdminUser 表示管理后台管理员账号，PasswordHash 存 bcrypt 散列。
type AdminUser struct {
	ID           int64
	Username     string
	PasswordHash string
	CreatedAt    int64 // Unix 秒
	UpdatedAt    int64 // Unix 秒
}
