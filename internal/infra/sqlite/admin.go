package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"strings"

	sqlitedrv "modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"

	"plumebot/internal/domain/entity"
)

func (s *Storage) ListGroupConfigs(ctx context.Context) ([]entity.GroupConfig, error) {
	rows, err := s.db.QueryContext(ctx, sqlListGroupConfigs)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []entity.GroupConfig
	for rows.Next() {
		var c entity.GroupConfig
		if err := rows.Scan(&c.GroupID, &c.Mode, &c.EnergyMax, &c.EnergyCost, &c.EnergyRecover,
			&c.EnergyThreshold, &c.CooldownSeconds, &c.ConsecutiveLimit, &c.RestSeconds,
			&c.QuietHoursStart, &c.QuietHoursEnd, &c.ShortMessageChars, &c.GroupMgmtEnabled); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func (s *Storage) DeleteGroupConfig(ctx context.Context, groupID string) error {
	res, err := s.db.ExecContext(ctx, sqlDeleteGroupConfig, groupID)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil {
		return err
	} else if n == 0 {
		return entity.ErrNotFound
	}
	return nil
}

func (s *Storage) ListPersonas(ctx context.Context) ([]entity.Persona, error) {
	rows, err := s.db.QueryContext(ctx, sqlListPersonas)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []entity.Persona
	for rows.Next() {
		var p entity.Persona
		if err := rows.Scan(&p.ID, &p.Agent, &p.Name, &p.SystemPrompt); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func (s *Storage) UpsertPersona(ctx context.Context, p entity.Persona) error {
	_, err := s.db.ExecContext(ctx, sqlUpsertPersona, p.Agent, p.Name, p.SystemPrompt)
	return err
}

func (s *Storage) ListJargonWithStatus(ctx context.Context, groupID string) ([]entity.Jargon, error) {
	rows, err := s.db.QueryContext(ctx, sqlListJargonWithStatus, groupID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []entity.Jargon
	for rows.Next() {
		var j entity.Jargon
		if err := rows.Scan(&j.GroupID, &j.Jargon, &j.Status); err != nil {
			return nil, err
		}
		out = append(out, j)
	}
	return out, rows.Err()
}

func (s *Storage) DeleteGroupProfile(ctx context.Context, groupID string) error {
	res, err := s.db.ExecContext(ctx, sqlDeleteGroupProfile, groupID)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil {
		return err
	} else if n == 0 {
		return entity.ErrNotFound
	}
	return nil
}

func (s *Storage) GetAdminUserByName(ctx context.Context, username string) (*entity.AdminUser, error) {
	row := s.db.QueryRowContext(ctx, sqlGetAdminUserByName, username)

	var u entity.AdminUser
	if err := row.Scan(&u.ID, &u.Username, &u.PasswordHash, &u.CreatedAt, &u.UpdatedAt); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, entity.ErrNotFound
		}
		return nil, err
	}
	return &u, nil
}

func (s *Storage) CreateAdminUser(ctx context.Context, u entity.AdminUser) (int64, error) {
	res, err := s.db.ExecContext(ctx, sqlCreateAdminUser, u.Username, u.PasswordHash, u.CreatedAt, u.UpdatedAt)
	if err != nil {
		if isUniqueConstraint(err) {
			return 0, entity.ErrConflict
		}
		return 0, err
	}
	return res.LastInsertId()
}

func (s *Storage) ListAdminUsers(ctx context.Context) ([]entity.AdminUser, error) {
	rows, err := s.db.QueryContext(ctx, sqlListAdminUsers)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []entity.AdminUser
	for rows.Next() {
		var u entity.AdminUser
		if err := rows.Scan(&u.ID, &u.Username, &u.PasswordHash, &u.CreatedAt, &u.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

func (s *Storage) UpdateAdminUserPassword(ctx context.Context, username, hash string) error {
	res, err := s.db.ExecContext(ctx, sqlUpdateAdminUserPassword, hash, username)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil {
		return err
	} else if n == 0 {
		return entity.ErrNotFound
	}
	return nil
}

func isUniqueConstraint(err error) bool {
	var se *sqlitedrv.Error
	if !errors.As(err, &se) {
		return false
	}
	if se.Code() != sqlite3.SQLITE_CONSTRAINT && se.Code() != sqlite3.SQLITE_CONSTRAINT_UNIQUE {
		return false
	}
	return strings.Contains(se.Error(), "UNIQUE constraint failed")
}
