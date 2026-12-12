package storage

import (
	"context"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/pulse/career-assistant/internal/domain"
)

// CalendarEvent — мероприятие, на которое записан студент, и статус записи.
type CalendarEvent struct {
	Event  domain.Event
	Status string // registered | waitlisted | attended | no_show
}

// ListUserCalendar — записи студента (кроме отменённых) за последние 30 дней и будущие.
func (s *Store) ListUserCalendar(ctx context.Context, userID string) ([]CalendarEvent, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+prefixed("e.", eventCols)+`, r.status FROM event_registrations r
		JOIN events e ON e.id = r.event_id
		WHERE r.user_id = $1 AND r.status <> 'cancelled' AND e.starts_at > now() - interval '30 days'
		ORDER BY e.starts_at LIMIT 500`, userID)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	var out []CalendarEvent
	for rows.Next() {
		var status string
		ev, err := scanEvent(extraScan{rows, &status})
		if err != nil {
			return nil, err
		}
		out = append(out, CalendarEvent{Event: *ev, Status: status})
	}
	return out, rows.Err()
}

// extraScan дописывает к сканированию мероприятия дополнительные столбцы.
type extraScan struct {
	row   pgx.Row
	extra *string
}

func (e extraScan) Scan(dest ...any) error { return e.row.Scan(append(dest, e.extra)...) }

func prefixed(p, cols string) string {
	parts := strings.Split(cols, ",")
	for i, c := range parts {
		parts[i] = p + strings.TrimSpace(c)
	}
	return strings.Join(parts, ", ")
}

func (s *Store) SetCalendarFeed(ctx context.Context, userID, tokenHash string) error {
	_, err := s.pool.Exec(ctx, `INSERT INTO calendar_feeds(user_id, token_hash) VALUES ($1, $2)
		ON CONFLICT (user_id) DO UPDATE SET token_hash = EXCLUDED.token_hash, created_at = now()`, userID, tokenHash)
	return mapErr(err)
}

func (s *Store) CalendarFeedUser(ctx context.Context, tokenHash string) (string, error) {
	var id string
	err := s.pool.QueryRow(ctx, `SELECT user_id FROM calendar_feeds WHERE token_hash = $1`, tokenHash).Scan(&id)
	return id, mapErr(err)
}

func (s *Store) CalendarFeedCreated(ctx context.Context, userID string) (time.Time, error) {
	var at time.Time
	err := s.pool.QueryRow(ctx, `SELECT created_at FROM calendar_feeds WHERE user_id = $1`, userID).Scan(&at)
	return at, mapErr(err)
}

func (s *Store) DeleteCalendarFeed(ctx context.Context, userID string) (bool, error) {
	tag, err := s.pool.Exec(ctx, `DELETE FROM calendar_feeds WHERE user_id = $1`, userID)
	return tag.RowsAffected() == 1, mapErr(err)
}
