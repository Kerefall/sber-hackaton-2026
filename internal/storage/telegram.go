package storage

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/pulse/career-assistant/internal/domain"
)

type TelegramLink struct {
	UserID   string
	ChatID   int64
	Username string
	Kinds    []string
	LinkedAt time.Time
}

// SaveTelegramCode сохраняет хеш одноразового кода привязки; прежние коды пользователя удаляются.
func (s *Store) SaveTelegramCode(ctx context.Context, userID, codeHash string, ttl time.Duration) (time.Time, error) {
	var exp time.Time
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `DELETE FROM telegram_link_codes WHERE user_id=$1 OR expires_at < now()`, userID); err != nil {
			return mapErr(err)
		}
		return mapErr(tx.QueryRow(ctx, `INSERT INTO telegram_link_codes(code_hash, user_id, expires_at)
			VALUES ($1,$2, now() + make_interval(secs => $3)) RETURNING expires_at`, codeHash, userID, ttl.Seconds()).Scan(&exp))
	})
	return exp, err
}

// ConsumeTelegramCode гасит код и привязывает чат к пользователю. Чат, привязанный раньше к другому
// аккаунту, переходит к новому (в одном чате — один студент). ErrNotFound — кода нет или он истёк.
func (s *Store) ConsumeTelegramCode(ctx context.Context, codeHash string, chatID int64, username string) (string, error) {
	var userID string
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `DELETE FROM telegram_link_codes WHERE code_hash=$1 AND expires_at > now() RETURNING user_id`,
			codeHash).Scan(&userID); err != nil {
			return mapErr(err)
		}
		if _, err := tx.Exec(ctx, `DELETE FROM telegram_links WHERE chat_id=$1 AND user_id<>$2`, chatID, userID); err != nil {
			return mapErr(err)
		}
		_, err := tx.Exec(ctx, `INSERT INTO telegram_links(user_id, chat_id, username) VALUES ($1,$2,$3)
			ON CONFLICT (user_id) DO UPDATE SET chat_id=EXCLUDED.chat_id, username=EXCLUDED.username, linked_at=now()`,
			userID, chatID, username)
		return mapErr(err)
	})
	return userID, err
}

func scanLink(row pgx.Row) (*TelegramLink, error) {
	var l TelegramLink
	if err := row.Scan(&l.UserID, &l.ChatID, &l.Username, &l.Kinds, &l.LinkedAt); err != nil {
		return nil, mapErr(err)
	}
	return &l, nil
}

func (s *Store) TelegramLinkByUser(ctx context.Context, userID string) (*TelegramLink, error) {
	return scanLink(s.pool.QueryRow(ctx, `SELECT user_id, chat_id, username, kinds, linked_at FROM telegram_links WHERE user_id=$1`, userID))
}

func (s *Store) TelegramLinkByChat(ctx context.Context, chatID int64) (*TelegramLink, error) {
	return scanLink(s.pool.QueryRow(ctx, `SELECT user_id, chat_id, username, kinds, linked_at FROM telegram_links WHERE chat_id=$1`, chatID))
}

func (s *Store) SetTelegramKinds(ctx context.Context, userID string, kinds []string) error {
	tag, err := s.pool.Exec(ctx, `UPDATE telegram_links SET kinds=$2 WHERE user_id=$1`, userID, nz(kinds))
	if err != nil {
		return mapErr(err)
	}
	if tag.RowsAffected() == 0 {
		return domain.ErrNotFound
	}
	return nil
}

func (s *Store) DeleteTelegramLink(ctx context.Context, userID string) (bool, error) {
	tag, err := s.pool.Exec(ctx, `DELETE FROM telegram_links WHERE user_id=$1`, userID)
	return tag.RowsAffected() > 0, mapErr(err)
}

func (s *Store) DeleteTelegramLinkByChat(ctx context.Context, chatID int64) (bool, error) {
	tag, err := s.pool.Exec(ctx, `DELETE FROM telegram_links WHERE chat_id=$1`, chatID)
	return tag.RowsAffected() > 0, mapErr(err)
}

// TelegramOutboxItem — уведомление к отправке.
type TelegramOutboxItem struct {
	ID       string
	UserID   string
	ChatID   int64
	Kind     string
	Title    string
	Body     string
	Attempts int
}

// Попыток доставки одного уведомления; уведомления старше этого срока в Telegram уже не шлём.
const (
	TelegramMaxAttempts = 5
	telegramFreshness   = "2 days"
)

// ClaimTelegramOutbox забирает до limit уведомлений к отправке и «арендует» их на lease:
// FOR UPDATE SKIP LOCKED и отметка tg_next_at не дают двум экземплярам сервиса отправить одно и то же.
// Берутся только уведомления, созданные после привязки, свежие и нужных студенту видов.
func (s *Store) ClaimTelegramOutbox(ctx context.Context, limit int, lease time.Duration) ([]TelegramOutboxItem, error) {
	rows, err := s.pool.Query(ctx, `
		WITH c AS (
			SELECT n.id, l.chat_id FROM notifications n JOIN telegram_links l ON l.user_id = n.user_id
			WHERE n.tg_sent_at IS NULL AND n.created_at >= l.linked_at AND n.created_at > now() - interval '`+telegramFreshness+`'
				AND (n.tg_next_at IS NULL OR n.tg_next_at <= now()) AND n.tg_attempts < $2
				AND (cardinality(l.kinds) = 0 OR n.kind = ANY(l.kinds))
			ORDER BY n.created_at LIMIT $1
			FOR UPDATE OF n SKIP LOCKED
		)
		UPDATE notifications n SET tg_attempts = n.tg_attempts + 1, tg_next_at = now() + make_interval(secs => $3)
		FROM c WHERE n.id = c.id
		RETURNING n.id, n.user_id, c.chat_id, n.kind, n.title, n.body, n.tg_attempts`, limit, TelegramMaxAttempts, lease.Seconds())
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	var out []TelegramOutboxItem
	for rows.Next() {
		var it TelegramOutboxItem
		if err := rows.Scan(&it.ID, &it.UserID, &it.ChatID, &it.Kind, &it.Title, &it.Body, &it.Attempts); err != nil {
			return nil, err
		}
		out = append(out, it)
	}
	return out, rows.Err()
}

func (s *Store) MarkTelegramSent(ctx context.Context, id string) error {
	_, err := s.pool.Exec(ctx, `UPDATE notifications SET tg_sent_at=now(), tg_error='' WHERE id=$1`, id)
	return mapErr(err)
}

// MarkTelegramFailed откладывает повтор на retryIn и запоминает причину.
func (s *Store) MarkTelegramFailed(ctx context.Context, id, reason string, retryIn time.Duration) error {
	_, err := s.pool.Exec(ctx, `UPDATE notifications SET tg_error=$2, tg_next_at = now() + make_interval(secs => $3) WHERE id=$1`,
		id, reason, retryIn.Seconds())
	return mapErr(err)
}

// TryAdvisoryLock пытается взять блокировку name, не дожидаясь её. Пока держится release не вызван,
// блокировка принадлежит этому экземпляру (например, только один сервер опрашивает Telegram).
func (s *Store) TryAdvisoryLock(ctx context.Context, name string) (release func(), ok bool, err error) {
	conn, err := s.pool.Acquire(ctx)
	if err != nil {
		return nil, false, err
	}
	if err := conn.QueryRow(ctx, `SELECT pg_try_advisory_lock(hashtextextended($1, 0))`, "pulse:"+name).Scan(&ok); err != nil {
		conn.Release()
		return nil, false, err
	}
	if !ok {
		conn.Release()
		return nil, false, nil
	}
	return func() {
		uctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if _, err := conn.Exec(uctx, `SELECT pg_advisory_unlock(hashtextextended($1, 0))`, "pulse:"+name); err != nil {
			conn.Conn().Close(uctx) //nolint:errcheck
		}
		conn.Release()
	}, true, nil
}
