package storage

import (
	"context"
	"time"

	"github.com/pulse/career-assistant/internal/domain"
)

// AcquireSessionLease берёт беседу в аренду на ttl, если она свободна, её аренда истекла
// или уже принадлежит owner. Возвращает false, если беседу обрабатывает кто-то другой.
func (s *Store) AcquireSessionLease(ctx context.Context, sessionID, owner string, ttl time.Duration) (bool, error) {
	tag, err := s.pool.Exec(ctx, `UPDATE chat_sessions
		SET lease_owner = $2, lease_until = clock_timestamp() + make_interval(secs => $3)
		WHERE id = $1 AND (lease_until IS NULL OR lease_until < clock_timestamp() OR lease_owner = $2)`,
		sessionID, owner, ttl.Seconds())
	if err != nil {
		return false, mapErr(err)
	}
	if tag.RowsAffected() == 1 {
		return true, nil
	}
	var exists bool
	if err := s.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM chat_sessions WHERE id = $1)`, sessionID).Scan(&exists); err != nil {
		return false, mapErr(err)
	}
	if !exists {
		return false, domain.ErrNotFound
	}
	return false, nil
}

// RenewSessionLease продлевает аренду, пока она принадлежит owner.
func (s *Store) RenewSessionLease(ctx context.Context, sessionID, owner string, ttl time.Duration) (bool, error) {
	tag, err := s.pool.Exec(ctx, `UPDATE chat_sessions SET lease_until = clock_timestamp() + make_interval(secs => $3)
		WHERE id = $1 AND lease_owner = $2`, sessionID, owner, ttl.Seconds())
	if err != nil {
		return false, mapErr(err)
	}
	return tag.RowsAffected() == 1, nil
}

// ReleaseSessionLease освобождает аренду (только свою).
func (s *Store) ReleaseSessionLease(ctx context.Context, sessionID, owner string) error {
	_, err := s.pool.Exec(ctx, `UPDATE chat_sessions SET lease_owner = NULL, lease_until = NULL
		WHERE id = $1 AND lease_owner = $2`, sessionID, owner)
	return mapErr(err)
}
