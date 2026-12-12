package storage

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// Segment — кому отправить рассылку. Пустые поля не сужают выборку; условия складываются через «и».
type Segment struct {
	RoleID         string   `json:"role_id,omitempty"`         // есть активный план к роли
	HasActivePlan  *bool    `json:"has_active_plan,omitempty"` // есть / нет активного плана
	InactiveDays   int      `json:"inactive_days,omitempty"`   // не появлялся N дней и больше
	ActiveWithin   int      `json:"active_within,omitempty"`   // появлялся за последние N дней
	CourseYears    []int    `json:"course_years,omitempty"`
	City           string   `json:"city,omitempty"`
	University     string   `json:"university,omitempty"`
	Interests      []string `json:"interests,omitempty"` // хотя бы один из интересов профиля
	RegisteredFrom string   `json:"registered_from,omitempty"`
	RegisteredTo   string   `json:"registered_to,omitempty"`
	Outcome        string   `json:"outcome,omitempty"`     // none — ещё нет стажировки/оффера/работы; any — уже есть
	RiskLevels     []string `json:"risk_levels,omitempty"` // high | medium | low — считает сервис
	StudentIDs     []string `json:"student_ids,omitempty"` // явный список (например, из отчёта о рисках)
}

// SegmentMember — студент, попавший в сегмент.
type SegmentMember struct {
	ID       string `json:"id"`
	FullName string `json:"full_name"`
}

// SegmentStudents выбирает студентов по условиям сегмента (без RiskLevels — его применяет сервис).
func (s *Store) SegmentStudents(ctx context.Context, seg Segment, limit int) ([]SegmentMember, error) {
	var where []string
	var args []any
	arg := func(v any) string {
		args = append(args, v)
		return fmt.Sprintf("$%d", len(args))
	}
	where = append(where, "u.role = 'student'")
	if seg.RoleID != "" {
		where = append(where, "EXISTS (SELECT 1 FROM trajectories t WHERE t.user_id = u.id AND t.status = 'active' AND t.role_id::text = "+arg(seg.RoleID)+")")
	}
	if seg.HasActivePlan != nil {
		cond := "EXISTS (SELECT 1 FROM trajectories t WHERE t.user_id = u.id AND t.status = 'active')"
		if !*seg.HasActivePlan {
			cond = "NOT " + cond
		}
		where = append(where, cond)
	}
	if seg.InactiveDays > 0 {
		where = append(where, "act.last < now() - make_interval(days => "+arg(seg.InactiveDays)+")")
	}
	if seg.ActiveWithin > 0 {
		where = append(where, "act.last >= now() - make_interval(days => "+arg(seg.ActiveWithin)+")")
	}
	if len(seg.CourseYears) > 0 {
		where = append(where, "p.course_year = ANY("+arg(seg.CourseYears)+")")
	}
	if seg.City != "" {
		where = append(where, "lower(p.city) = lower("+arg(seg.City)+")")
	}
	if seg.University != "" {
		where = append(where, "lower(p.university) = lower("+arg(seg.University)+")")
	}
	if len(seg.Interests) > 0 {
		lower := make([]string, len(seg.Interests))
		for i, x := range seg.Interests {
			lower[i] = strings.ToLower(x)
		}
		where = append(where, "EXISTS (SELECT 1 FROM jsonb_array_elements_text(p.interests) i WHERE lower(i) = ANY("+arg(lower)+"))")
	}
	if seg.RegisteredFrom != "" {
		where = append(where, "u.created_at >= "+arg(seg.RegisteredFrom)+"::date")
	}
	if seg.RegisteredTo != "" {
		where = append(where, "u.created_at < "+arg(seg.RegisteredTo)+"::date + 1")
	}
	switch seg.Outcome {
	case "none":
		where = append(where, "NOT EXISTS (SELECT 1 FROM outcomes o WHERE o.user_id = u.id AND o.kind IN ('internship', 'offer', 'job'))")
	case "any":
		where = append(where, "EXISTS (SELECT 1 FROM outcomes o WHERE o.user_id = u.id AND o.kind IN ('internship', 'offer', 'job'))")
	}
	if len(seg.StudentIDs) > 0 {
		where = append(where, "u.id::text = ANY("+arg(seg.StudentIDs)+")")
	}
	sql := `SELECT u.id, u.full_name FROM users u
LEFT JOIN student_profiles p ON p.user_id = u.id
LEFT JOIN LATERAL (SELECT greatest(u.created_at,
    (SELECT max(m.created_at) FROM chat_messages m JOIN chat_sessions cs ON cs.id = m.session_id WHERE cs.user_id = u.id AND m.role = 'user'),
    (SELECT max(ts.completed_at) FROM trajectory_steps ts JOIN trajectories t ON t.id = ts.trajectory_id WHERE t.user_id = u.id),
    (SELECT max(r.created_at) FROM event_registrations r WHERE r.user_id = u.id),
    (SELECT max(a.started_at) FROM skill_check_attempts a WHERE a.user_id = u.id)) AS last) act ON true
WHERE ` + strings.Join(where, " AND ") + ` ORDER BY u.full_name, u.id LIMIT ` + arg(limit)
	rows, err := s.pool.Query(ctx, sql, args...)
	if err != nil {
		return nil, mapErr(err)
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (SegmentMember, error) {
		var m SegmentMember
		err := r.Scan(&m.ID, &m.FullName)
		return m, err
	})
}

// Broadcast — отправленная рассылка со статистикой прочтений.
type Broadcast struct {
	ID         string          `json:"id"`
	AuthorID   string          `json:"author_id,omitempty"`
	AuthorName string          `json:"author_name"`
	Title      string          `json:"title"`
	Body       string          `json:"body"`
	Segment    json.RawMessage `json:"segment"`
	Recipients int             `json:"recipients"`
	Read       int             `json:"read"`
	CreatedAt  time.Time       `json:"created_at"`
}

// SendBroadcast сохраняет рассылку и создаёт уведомления получателям в одной транзакции.
func (s *Store) SendBroadcast(ctx context.Context, b *Broadcast, userIDs []string) error {
	return mapErr(pgx.BeginTxFunc(ctx, s.pool, pgx.TxOptions{}, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `INSERT INTO broadcasts(author_id, title, body, segment, recipients) VALUES ($1,$2,$3,$4,$5)
			RETURNING id, created_at`, nullable(b.AuthorID), b.Title, b.Body, b.Segment, len(userIDs)).Scan(&b.ID, &b.CreatedAt); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `INSERT INTO notifications(user_id, kind, title, body, ref_kind, ref_id, dedup_key)
			SELECT uid::uuid, 'broadcast', $2, $3, 'broadcast', $1, 'broadcast:' || $1 || ':' || uid FROM unnest($4::text[]) AS uid
			ON CONFLICT (dedup_key) DO NOTHING`, b.ID, b.Title, b.Body, userIDs)
		b.Recipients = len(userIDs)
		return err
	}))
}

func (s *Store) ListBroadcasts(ctx context.Context, limit int) ([]Broadcast, error) {
	rows, err := s.pool.Query(ctx, `SELECT b.id, coalesce(b.author_id::text, ''), coalesce(u.full_name, ''), b.title, b.body, b.segment,
		b.recipients, (SELECT count(*) FROM notifications n WHERE n.ref_kind = 'broadcast' AND n.ref_id = b.id::text AND n.read_at IS NOT NULL),
		b.created_at FROM broadcasts b LEFT JOIN users u ON u.id = b.author_id ORDER BY b.created_at DESC LIMIT $1`, limit)
	if err != nil {
		return nil, mapErr(err)
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (Broadcast, error) {
		var b Broadcast
		err := r.Scan(&b.ID, &b.AuthorID, &b.AuthorName, &b.Title, &b.Body, &b.Segment, &b.Recipients, &b.Read, &b.CreatedAt)
		return b, err
	})
}

// BroadcastsSince — сколько рассылок автор отправил с момента t (защита от случайных повторов).
func (s *Store) BroadcastsSince(ctx context.Context, authorID string, t time.Time) (int, error) {
	var n int
	err := s.pool.QueryRow(ctx, `SELECT count(*) FROM broadcasts WHERE author_id = $1 AND created_at >= $2`, authorID, t).Scan(&n)
	return n, mapErr(err)
}
