package storage

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/pulse/career-assistant/internal/domain"
)

// StaffNote — заметка или задача куратора по студенту.
type StaffNote struct {
	ID           string     `json:"id"`
	StudentID    string     `json:"student_id"`
	StudentName  string     `json:"student_name"`
	AuthorID     string     `json:"author_id,omitempty"`
	AuthorName   string     `json:"author_name"`
	Kind         string     `json:"kind"` // note | task
	Body         string     `json:"body"`
	Pinned       bool       `json:"pinned"`
	AssigneeID   string     `json:"assignee_id,omitempty"`
	AssigneeName string     `json:"assignee_name,omitempty"`
	DueOn        *time.Time `json:"due_on,omitempty"`
	DoneAt       *time.Time `json:"done_at,omitempty"`
	DoneBy       string     `json:"done_by,omitempty"`
	CreatedAt    time.Time  `json:"created_at"`
	UpdatedAt    time.Time  `json:"updated_at"`
}

const staffNoteSelect = `SELECT n.id, n.student_id, coalesce(st.full_name, ''), coalesce(n.author_id::text, ''),
	coalesce(au.full_name, ''), n.kind, n.body, n.pinned, coalesce(n.assignee_id::text, ''), coalesce(asg.full_name, ''),
	n.due_on, n.done_at, coalesce(n.done_by::text, ''), n.created_at, n.updated_at
	FROM staff_notes n
	JOIN users st ON st.id = n.student_id
	LEFT JOIN users au ON au.id = n.author_id
	LEFT JOIN users asg ON asg.id = n.assignee_id`

func scanStaffNote(row pgx.Row) (*StaffNote, error) {
	var n StaffNote
	if err := row.Scan(&n.ID, &n.StudentID, &n.StudentName, &n.AuthorID, &n.AuthorName, &n.Kind, &n.Body, &n.Pinned,
		&n.AssigneeID, &n.AssigneeName, &n.DueOn, &n.DoneAt, &n.DoneBy, &n.CreatedAt, &n.UpdatedAt); err != nil {
		return nil, mapErr(err)
	}
	return &n, nil
}

func (s *Store) queryStaffNotes(ctx context.Context, sql string, args ...any) ([]StaffNote, error) {
	rows, err := s.pool.Query(ctx, sql, args...)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	out := []StaffNote{}
	for rows.Next() {
		n, err := scanStaffNote(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *n)
	}
	return out, mapErr(rows.Err())
}

func (s *Store) AddStaffNote(ctx context.Context, n *StaffNote) error {
	var id string
	if err := s.pool.QueryRow(ctx, `INSERT INTO staff_notes(student_id, author_id, kind, body, pinned, assignee_id, due_on)
		VALUES ($1,$2,$3,$4,$5,$6,$7) RETURNING id`, n.StudentID, nullable(n.AuthorID), n.Kind, n.Body, n.Pinned,
		nullable(n.AssigneeID), n.DueOn).Scan(&id); err != nil {
		return mapErr(err)
	}
	got, err := s.GetStaffNote(ctx, id)
	if err != nil {
		return err
	}
	*n = *got
	return nil
}

func (s *Store) GetStaffNote(ctx context.Context, id string) (*StaffNote, error) {
	return scanStaffNote(s.pool.QueryRow(ctx, staffNoteSelect+` WHERE n.id = $1`, id))
}

// StaffNotes — всё по студенту: закреплённые сверху, затем открытые задачи, затем по дате.
func (s *Store) StaffNotes(ctx context.Context, studentID string) ([]StaffNote, error) {
	return s.queryStaffNotes(ctx, staffNoteSelect+` WHERE n.student_id = $1
		ORDER BY n.pinned DESC, (n.kind = 'task' AND n.done_at IS NULL) DESC, n.created_at DESC LIMIT 500`, studentID)
}

func (s *Store) CountStaffNotes(ctx context.Context, studentID string) (int, error) {
	var n int
	err := s.pool.QueryRow(ctx, `SELECT count(*) FROM staff_notes WHERE student_id = $1`, studentID).Scan(&n)
	return n, mapErr(err)
}

// StaffTasks — задачи куратора: assignee "" — все; status open | done | all.
func (s *Store) StaffTasks(ctx context.Context, assignee, status string, limit int) ([]StaffNote, error) {
	where := ` WHERE n.kind = 'task' AND ($1 = '' OR n.assignee_id::text = $1)`
	switch status {
	case "open":
		where += ` AND n.done_at IS NULL`
	case "done":
		where += ` AND n.done_at IS NOT NULL`
	}
	return s.queryStaffNotes(ctx, staffNoteSelect+where+`
		ORDER BY n.done_at IS NOT NULL, n.due_on NULLS LAST, n.created_at DESC LIMIT $2`, assignee, limit)
}

// StaffTasksDue — открытые задачи со сроком не позже day (для напоминаний исполнителю).
func (s *Store) StaffTasksDue(ctx context.Context, day time.Time) ([]StaffNote, error) {
	return s.queryStaffNotes(ctx, staffNoteSelect+` WHERE n.kind = 'task' AND n.done_at IS NULL AND n.assignee_id IS NOT NULL
		AND n.due_on <= $1 ORDER BY n.due_on LIMIT 5000`, day)
}

// UpdateStaffNote меняет запись под блокировкой строки.
func (s *Store) UpdateStaffNote(ctx context.Context, id string, fn func(n *StaffNote) error) (*StaffNote, error) {
	err := pgx.BeginTxFunc(ctx, s.pool, pgx.TxOptions{}, func(tx pgx.Tx) error {
		n, err := scanStaffNote(tx.QueryRow(ctx, staffNoteSelect+` WHERE n.id = $1 FOR UPDATE OF n`, id))
		if err != nil {
			return err
		}
		if err := fn(n); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `UPDATE staff_notes SET body=$2, pinned=$3, assignee_id=$4, due_on=$5, done_at=$6, done_by=$7,
			updated_at=now() WHERE id=$1`, id, n.Body, n.Pinned, nullable(n.AssigneeID), n.DueOn, n.DoneAt, nullable(n.DoneBy))
		return err
	})
	if err != nil {
		return nil, mapErr(err)
	}
	return s.GetStaffNote(ctx, id)
}

func (s *Store) DeleteStaffNote(ctx context.Context, id string) error {
	tag, err := s.pool.Exec(ctx, `DELETE FROM staff_notes WHERE id = $1`, id)
	if err != nil {
		return mapErr(err)
	}
	if tag.RowsAffected() == 0 {
		return domain.ErrNotFound
	}
	return nil
}
