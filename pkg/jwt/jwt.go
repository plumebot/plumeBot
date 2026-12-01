// Package jwt 封装基于 HS256 的 JWT 签发与验签。
package jwt

import (
	"errors"
	"time"

	jwtgo "github.com/golang-jwt/jwt/v5"
)

// ErrInvalidToken 表示 token 无效、过期或验签失败。
var ErrInvalidToken = errors.New("invalid token")

type Claims struct {
	Username string `json:"username"`
	jwtgo.RegisteredClaims
}

// Manager 负责按配置密钥和有效期签发与校验 token。
type Manager struct {
	secret []byte
	ttl    time.Duration
}

func NewManager(secret string, ttl time.Duration) *Manager {
	return &Manager{secret: []byte(secret), ttl: ttl}
}

// Sign 为指定用户签发 HS256 token，返回 token 字符串及过期时间戳（秒）。
func (m *Manager) Sign(username string) (token string, expiresAt int64, err error) {
	now := time.Now()
	claims := Claims{
		Username: username,
		RegisteredClaims: jwtgo.RegisteredClaims{
			IssuedAt:  jwtgo.NewNumericDate(now),
			ExpiresAt: jwtgo.NewNumericDate(now.Add(m.ttl)),
		},
	}
	tok := jwtgo.NewWithClaims(jwtgo.SigningMethodHS256, claims)
	signed, err := tok.SignedString(m.secret)
	if err != nil {
		return "", 0, err
	}
	return signed, now.Add(m.ttl).Unix(), nil
}

// Verify 校验并解析 token，任意验签失败均返回 ErrInvalidToken。
func (m *Manager) Verify(tokenString string) (*Claims, error) {
	claims := &Claims{}
	tok, err := jwtgo.ParseWithClaims(tokenString, claims,
		func(*jwtgo.Token) (any, error) { return m.secret, nil },
		jwtgo.WithValidMethods([]string{jwtgo.SigningMethodHS256.Alg()}),
		jwtgo.WithExpirationRequired(),
	)
	if err != nil || !tok.Valid {
		return nil, ErrInvalidToken
	}
	return claims, nil
}