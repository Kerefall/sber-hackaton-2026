package storage

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/pulse/career-assistant/internal/domain"
)

// ---------- Запись на мероприятия ----------
//
// Все операции записи блокируют строку мероприятия (SELECT … FOR UPDATE): подсчёт свободных мест
// и выбор следующего из листа ожидания идут строго по очереди, поэтому мест не бывает «минус одно».

type eventLock struct {
	capacity int
	startsAt time.Time
	title    string
}

func lockEvent(ctx context.Context, tx pgx.Tx, eventID string) (*eventLock, error) {
	var e eventLock
	err := tx.QueryRow(ctx, `SELECT capacity, starts_at, title FROM events WHERE id=$1 FOR UPDATE`, eventID).Scan(&e.capacity, &e.startsAt, &e.title)
	if err != nil {
		return nil, mapErr(err)
	}
	return &e, nil
}

func takenSeats(ctx context.Context, q querier, eventID string) (int, error) {
	var n int
	err := q.QueryRow(ctx, `SELECT count(*) FROM event_registrations WHERE event_id=$1 AND status IN ('registered','attended')`, eventID).Scan(&n)
	return n, err
}

func waitlistPosition(ctx context.Context, q querier, eventID string, queueNo int64) (int, error) {
	var n int
	err := q.QueryRow(ctx, `SELECT count(*) FROM event_registrations WHERE event_id=$1 AND status='waitlisted' AND queue_no <= $2`, eventID, queueNo).Scan(&n)
	return n, err
}

const regCols = `r.id, r.event_id, r.user_id, r.status, r.queue_no, r.queued_at, r.created_at, r.updated_at`

func scanReg(row pgx.Row, extra ...any) (*domain.EventRegistration, error) {
	var r domain.EventRegistration
	dst := append([]any{&r.ID, &r.EventID, &r.UserID, &r.Status, &r.QueueNo, &r.QueuedAt, &r.CreatedAt, &r.UpdatedAt}, extra...)
	if err := row.Scan(dst...); err != nil {
		return nil, mapErr(err)
	}
	return &r, nil
}

// RegisterForEvent записывает на мероприятие или ставит в лист ожидания. Повторный вызов
// для действующей записи ничего не меняет (идемпотентно).
func (s *Store) RegisterForEvent(ctx context.Context, eventID, userID string, now time.Time) (*domain.EventRegistration, error) {
	var out *domain.EventRegistration
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		ev, err := lockEvent(ctx, tx, eventID)
		if err != nil {
			return err
		}
		if !ev.startsAt.After(now) {
			return fmt.Errorf("%w: мероприятие уже началось или прошло", domain.ErrValidation)
		}
		cur, err := scanReg(tx.QueryRow(ctx, `SELECT `+regCols+` FROM event_registrations r WHERE event_id=$1 AND user_id=$2`, eventID, userID))
		if err == nil && (cur.Status == "registered" || cur.Status == "waitlisted" || cur.Status == "attended") {
			out = cur
			return nil
		}
		taken, err := takenSeats(ctx, tx, eventID)
		if err != nil {
			return err
		}
		status := "registered"
		if ev.capacity > 0 && taken >= ev.capacity {
			status = "waitlisted"
		}
		// повторная запись после отмены встаёт в конец очереди
		out, err = scanReg(tx.QueryRow(ctx, `INSERT INTO event_registrations AS r (event_id, user_id, status) VALUES ($1,$2,$3)
			ON CONFLICT (event_id, user_id) DO UPDATE SET status=EXCLUDED.status, queue_no=nextval('event_queue_seq'), queued_at=now(), updated_at=now()
			RETURNING `+regCols, eventID, userID, status))
		return err
	})
	if err != nil {
		return nil, err
	}
	return s.withPosition(ctx, out)
}

// CancelRegistration отменяет запись. Если освободилось место, первый из листа ожидания
// переводится в участники, и ему в той же транзакции создаётся уведомление (notify).
// Возвращает запись того, кого перевели, или nil.
func (s *Store) CancelRegistration(ctx context.Context, eventID, userID string, notify func(eventTitle string, startsAt time.Time) domain.Notification) (*domain.EventRegistration, error) {
	var promoted *domain.EventRegistration
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		ev, err := lockEvent(ctx, tx, eventID)
		if err != nil {
			return err
		}
		var was string
		err = tx.QueryRow(ctx, `SELECT status FROM event_registrations WHERE event_id=$1 AND user_id=$2
			AND status IN ('registered','waitlisted') FOR UPDATE`, eventID, userID).Scan(&was)
		if err != nil {
			return mapErr(err) // нет действующей записи → not found
		}
		if _, err := tx.Exec(ctx, `UPDATE event_registrations SET status='cancelled', updated_at=now() WHERE event_id=$1 AND user_id=$2`, eventID, userID); err != nil {
			return mapErr(err)
		}
		if was != "registered" {
			return nil
		}
		taken, err := takenSeats(ctx, tx, eventID)
		if err != nil {
			return err
		}
		if ev.capacity > 0 && taken >= ev.capacity {
			return nil
		}
		promoted, err = scanReg(tx.QueryRow(ctx, `UPDATE event_registrations r SET status='registered', updated_at=now()
			WHERE id = (SELECT id FROM event_registrations WHERE event_id=$1 AND status='waitlisted' ORDER BY queue_no LIMIT 1)
			RETURNING `+regCols, eventID))
		if err == domain.ErrNotFound {
			promoted = nil
			return nil
		}
		if err != nil {
			return err
		}
		if notify != nil {
			n := notify(ev.title, ev.startsAt)
			n.UserID = promoted.UserID
			return addNotification(ctx, tx, &n)
		}
		return nil
	})
	return promoted, err
}

// SetAttendance отмечает посещение (attended) или неявку (no_show). Только для действующей записи.
func (s *Store) SetAttendance(ctx context.Context, eventID, userID string, attended bool) (*domain.EventRegistration, error) {
	status := "no_show"
	if attended {
		status = "attended"
	}
	return scanReg(s.pool.QueryRow(ctx, `UPDATE event_registrations r SET status=$3, updated_at=now()
		WHERE event_id=$1 AND user_id=$2 AND status IN ('registered','attended','no_show') RETURNING `+regCols, eventID, userID, status))
}

func (s *Store) GetRegistration(ctx context.Context, eventID, userID string) (*domain.EventRegistration, error) {
	r, err := scanReg(s.pool.QueryRow(ctx, `SELECT `+regCols+` FROM event_registrations r WHERE event_id=$1 AND user_id=$2`, eventID, userID))
	if err != nil {
		return nil, err
	}
	return s.withPosition(ctx, r)
}

func (s *Store) withPosition(ctx context.Context, r *domain.EventRegistration) (*domain.EventRegistration, error) {
	if r.Status == "waitlisted" {
		pos, err := waitlistPosition(ctx, s.pool, r.EventID, r.QueueNo)
		if err != nil {
			return nil, err
		}
		r.Position = pos
	}
	return r, nil
}

// EventCounts — занятые места и длина листа ожидания.
func (s *Store) EventCounts(ctx context.Context, eventID string) (registered, waitlist int, err error) {
	err = s.pool.QueryRow(ctx, `SELECT count(*) FILTER (WHERE status IN ('registered','attended')),
		count(*) FILTER (WHERE status='waitlisted') FROM event_registrations WHERE event_id=$1`, eventID).Scan(&registered, &waitlist)
	return registered, waitlist, err
}

// ListUserRegistrations — записи студента (кроме отменённых), ближайшие мероприятия первыми.
func (s *Store) ListUserRegistrations(ctx context.Context, userID string) ([]domain.EventRegistration, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+regCols+`, e.title, e.starts_at FROM event_registrations r
		JOIN events e ON e.id=r.event_id WHERE r.user_id=$1 AND r.status <> 'cancelled' ORDER BY e.starts_at`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []domain.EventRegistration
	for rows.Next() {
		var title string
		var at time.Time
		r, err := scanReg(rows, &title, &at)
		if err != nil {
			return nil, err
		}
		r.EventTitle, r.EventStartsAt = title, &at
		if r, err = s.withPosition(ctx, r); err != nil {
			return nil, err
		}
		out = append(out, *r)
	}
	return out, rows.Err()
}

// ListEventRegistrations — список участников и очереди для куратора.
func (s *Store) ListEventRegistrations(ctx context.Context, eventID string) ([]domain.EventRegistration, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+regCols+`, u.full_name, u.email FROM event_registrations r
		JOIN users u ON u.id=r.user_id WHERE r.event_id=$1
		ORDER BY CASE r.status WHEN 'attended' THEN 0 WHEN 'registered' THEN 1 WHEN 'no_show' THEN 2 WHEN 'waitlisted' THEN 3 ELSE 4 END, r.queue_no`, eventID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []domain.EventRegistration
	pos := 0
	for rows.Next() {
		var name, email string
		r, err := scanReg(rows, &name, &email)
		if err != nil {
			return nil, err
		}
		r.UserName, r.UserEmail = name, email
		if r.Status == "waitlisted" {
			pos++
			r.Position = pos
		}
		out = append(out, *r)
	}
	return out, rows.Err()
}

// RegistrationsStartingBetween — действующие записи на мероприятия, которые начнутся в окне (для напоминаний).
func (s *Store) RegistrationsStartingBetween(ctx context.Context, from, to time.Time) ([]domain.EventRegistration, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+regCols+`, e.title, e.starts_at FROM event_registrations r
		JOIN events e ON e.id=r.event_id WHERE r.status='registered' AND e.starts_at >= $1 AND e.starts_at < $2`, from, to)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []domain.EventRegistration
	for rows.Next() {
		var title string
		var at time.Time
		r, err := scanReg(rows, &title, &at)
		if err != nil {
			return nil, err
		}
		r.EventTitle, r.EventStartsAt = title, &at
		out = append(out, *r)
	}
	return out, rows.Err()
}

// SetEventStepStatus переводит шаги-мероприятия в траекториях пользователя (кроме архивных)
// в новый статус. Завершённые шаги не трогает.
func (s *Store) SetEventStepStatus(ctx context.Context, userID, eventID, status string) (int64, error) {
	var completed *time.Time
	if status == "done" {
		now := time.Now()
		completed = &now
	}
	tag, err := s.pool.Exec(ctx, `UPDATE trajectory_steps st SET status=$3, completed_at=$4
		FROM trajectories t WHERE t.id=st.trajectory_id AND t.user_id=$1 AND t.status <> 'archived'
		AND st.kind='event' AND st.ref_id=$2 AND st.status NOT IN ('done', $3)`, userID, eventID, status, completed)
	if err != nil {
		return 0, mapErr(err)
	}
	return tag.RowsAffected(), nil
}

// ---------- Уведомления ----------

const insertNotification = `INSERT INTO notifications(user_id, kind, title, body, ref_kind, ref_id, dedup_key)
	VALUES ($1,$2,$3,$4,$5,$6,$7) ON CONFLICT (dedup_key) DO NOTHING`

func addNotification(ctx context.Context, q querier, n *domain.Notification) error {
	_, err := q.Exec(ctx, insertNotification,
		n.UserID, n.Kind, n.Title, n.Body, n.RefKind, n.RefID, nullable(n.DedupKey))
	return mapErr(err)
}

// AddNotification создаёт уведомление. Если такой dedup_key уже есть, ничего не делает и возвращает false.
func (s *Store) AddNotification(ctx context.Context, n *domain.Notification) (bool, error) {
	var id string
	err := s.pool.QueryRow(ctx, insertNotification+` RETURNING id`,
		n.UserID, n.Kind, n.Title, n.Body, n.RefKind, n.RefID, nullable(n.DedupKey)).Scan(&id)
	if err == pgx.ErrNoRows {
		return false, nil // уже было
	}
	if err != nil {
		return false, mapErr(err)
	}
	n.ID = id
	return true, nil
}

func (s *Store) ListNotifications(ctx context.Context, userID string, unreadOnly bool, limit int) ([]domain.Notification, int, error) {
	if limit <= 0 || limit > 100 {
		limit = 50
	}
	rows, err := s.pool.Query(ctx, `SELECT id, kind, title, body, ref_kind, ref_id, read_at, created_at FROM notifications
		WHERE user_id=$1 AND ($2 = false OR read_at IS NULL) ORDER BY created_at DESC LIMIT $3`, userID, unreadOnly, limit)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	out := []domain.Notification{}
	for rows.Next() {
		var n domain.Notification
		if err := rows.Scan(&n.ID, &n.Kind, &n.Title, &n.Body, &n.RefKind, &n.RefID, &n.ReadAt, &n.CreatedAt); err != nil {
			return nil, 0, err
		}
		out = append(out, n)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, err
	}
	var unread int
	err = s.pool.QueryRow(ctx, `SELECT count(*) FROM notifications WHERE user_id=$1 AND read_at IS NULL`, userID).Scan(&unread)
	return out, unread, err
}

// MarkNotificationsRead отмечает прочитанными указанные уведомления (или все, если ids пуст).
func (s *Store) MarkNotificationsRead(ctx context.Context, userID string, ids []string) (int64, error) {
	var tag interface{ RowsAffected() int64 }
	var err error
	if len(ids) == 0 {
		tag, err = s.pool.Exec(ctx, `UPDATE notifications SET read_at=now() WHERE user_id=$1 AND read_at IS NULL`, userID)
	} else {
		tag, err = s.pool.Exec(ctx, `UPDATE notifications SET read_at=now() WHERE user_id=$1 AND read_at IS NULL AND id = ANY($2::uuid[])`, userID, ids)
	}
	if err != nil {
		return 0, mapErr(err)
	}
	return tag.RowsAffected(), nil
}

// NotifiableStudents — студенты, которым есть смысл писать: с принятой траекторией
// или с активностью в диалоге за последние 30 дней.
func (s *Store) NotifiableStudents(ctx context.Context) ([]string, error) {
	rows, err := s.pool.Query(ctx, `SELECT user_id FROM trajectories WHERE status='active'
		UNION SELECT user_id FROM chat_sessions WHERE updated_at > now() - interval '30 days'`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}
