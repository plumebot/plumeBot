package admin

import (
	"context"
	"errors"
	"time"

	"golang.org/x/crypto/bcrypt"

	"plumebot/internal/domain/entity"
	"plumebot/pkg/logger"
)

// Register 创建首个管理员账号并签发 token。
func (s *Service) Register(ctx context.Context, username, password string) (*entity.AuthResult, error) {
	if err := validateAuthInput(username, password); err != nil {
		return nil, err
	}
	users, err := s.store.ListAdminUsers(ctx)
	if err != nil {
		return nil, err
	}
	if len(users) > 0 {
		return nil, entity.ErrAlreadyRegistered
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		logger.From(ctx).Warn("admin 注册失败：密码散列错误", logger.S("username", username),
			logger.S("ip", ClientIPFrom(ctx)), logger.Err(err))
		return nil, err
	}
	now := time.Now().Unix()
	if _, err := s.store.CreateAdminUser(ctx, entity.AdminUser{
		Username:     username,
		PasswordHash: string(hash),
		CreatedAt:    now,
		UpdatedAt:    now,
	}); err != nil {
		return nil, err
	}
	logger.From(ctx).Info("admin 注册首个账号",
		logger.S("username", username), logger.S("ip", ClientIPFrom(ctx)))
	return s.issueToken(username)
}

// Login 校验用户名和密码，成功时签发 token。
func (s *Service) Login(ctx context.Context, username, password string) (*entity.AuthResult, error) {
	u, err := s.store.GetAdminUserByName(ctx, username)
	if err != nil {
		if errors.Is(err, entity.ErrNotFound) {
			return nil, entity.ErrInvalidCredentials
		}
		return nil, err
	}
	if bcrypt.CompareHashAndPassword([]byte(u.PasswordHash), []byte(password)) != nil {
		logger.From(ctx).Warn("admin 登录失败",
			logger.S("username", username), logger.S("ip", ClientIPFrom(ctx)))
		return nil, entity.ErrInvalidCredentials
	}
	logger.From(ctx).Info("admin 登录成功",
		logger.S("username", username), logger.S("ip", ClientIPFrom(ctx)))
	return s.issueToken(username)
}

// ChangePassword 校验旧密码后更新管理员密码。
func (s *Service) ChangePassword(ctx context.Context, username, oldPwd, newPwd string) error {
	if err := validatePassword(newPwd); err != nil {
		return err
	}
	u, err := s.store.GetAdminUserByName(ctx, username)
	if err != nil {
		return err
	}
	if bcrypt.CompareHashAndPassword([]byte(u.PasswordHash), []byte(oldPwd)) != nil {
		logger.From(ctx).Warn("admin 改密失败：旧密码错误",
			logger.S("username", username), logger.S("ip", ClientIPFrom(ctx)))
		return entity.ErrWrongOldPassword
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(newPwd), bcrypt.DefaultCost)
	if err != nil {
		logger.From(ctx).Warn("admin 改密失败：密码散列错误",
			logger.S("username", username), logger.S("ip", ClientIPFrom(ctx)), logger.Err(err))
		return err
	}
	if err := s.store.UpdateAdminUserPassword(ctx, username, string(hash)); err != nil {
		return err
	}
	logger.From(ctx).Info("admin 修改密码",
		logger.S("username", username), logger.S("ip", ClientIPFrom(ctx)))
	return nil
}

// AuthStatus 返回是否已注册管理员。
func (s *Service) AuthStatus(ctx context.Context) (bool, error) {
	users, err := s.store.ListAdminUsers(ctx)
	if err != nil {
		return false, err
	}
	return len(users) > 0, nil
}
