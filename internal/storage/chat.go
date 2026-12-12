package storage

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/pulse/career-assistant/internal/domain"
)

// ---------- Сессии диалога ----------

const sessionCols = `id, user_id, mode, role_id, title, state, status, created_at, updated_at`

func scanSession(row interface{ Scan(...any) error }) (*domain.ChatSession, error) {
	var cs domain.ChatSession
	var role *string
	if err := row.Scan(&cs.ID, &cs.UserID, &cs.Mode, &role, &cs.Title, &cs.State, &cs.Status, &cs.CreatedAt, &cs.UpdatedAt); err != nil {
		return nil, mapErr(err)
	}
	cs.RoleID = deref(role)
	return &cs, nil
}

func (s *Store) CreateSession(ctx context.Context, cs *domain.ChatSession) error {
	return mapErr(s.pool.QueryRow(ctx, `INSERT INTO chat_sessions(user_id, mode, role_id, title, state, status)
		VALUES ($1,$2,$3,$4,$5,'active') RETURNING id, status, created_at, updated_at`,
		cs.UserID, cs.Mode, nullable(cs.RoleID), cs.Title, cs.State).Scan(&cs.ID, &cs.Status, &cs.CreatedAt, &cs.UpdatedAt))
}

func (s *Store) GetSession(ctx context.Context, id string) (*domain.ChatSession, error) {
	return scanSession(s.pool.QueryRow(ctx, `SELECT `+sessionCols+` FROM chat_sessions WHERE id=$1`, id))
}

func (s *Store) ListSessions(ctx context.Context, userID string) ([]domain.ChatSession, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+sessionCols+` FROM chat_sessions WHERE user_id=$1 ORDER BY updated_at DESC`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []domain.ChatSession
	for rows.Next() {
		cs, err := scanSession(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *cs)
	}
	return out, rows.Err()
}

func (s *Store) UpdateSession(ctx context.Context, cs *domain.ChatSession) error {
	cs.UpdatedAt = time.Now()
	_, err := s.pool.Exec(ctx, `UPDATE chat_sessions SET title=$2, state=$3, status=$4, updated_at=$5 WHERE id=$1`,
		cs.ID, cs.Title, cs.State, cs.Status, cs.UpdatedAt)
	return mapErr(err)
}

func (s *Store) DeleteSession(ctx context.Context, id string) error {
	return s.deleteBy(ctx, "chat_sessions", id)
}

func (s *Store) AddMessage(ctx context.Context, m *domain.ChatMessage) error {
	meta := m.Meta
	if meta == nil {
		meta = map[string]any{}
	}
	return mapErr(s.pool.QueryRow(ctx, `INSERT INTO chat_messages(session_id, role, content, meta) VALUES ($1,$2,$3,$4)
		RETURNING id, created_at`, m.SessionID, m.Role, m.Content, meta).Scan(&m.ID, &m.CreatedAt))
}

func (s *Store) UpdateMessageMeta(ctx context.Context, id string, meta map[string]any) error {
	_, err := s.pool.Exec(ctx, `UPDATE chat_messages SET meta = meta || $2 WHERE id=$1`, id, meta)
	return mapErr(err)
}

// ListMessages возвращает последние limit сообщений в хронологическом порядке.
func (s *Store) ListMessages(ctx context.Context, sessionID string, limit int) ([]domain.ChatMessage, error) {
	rows, err := s.pool.Query(ctx, `SELECT id, session_id, role, content, meta, created_at FROM (
		SELECT * FROM chat_messages WHERE session_id=$1 ORDER BY created_at DESC LIMIT $2) t ORDER BY created_at`, sessionID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []domain.ChatMessage
	for rows.Next() {
		var m domain.ChatMessage
		if err := rows.Scan(&m.ID, &m.SessionID, &m.Role, &m.Content, &m.Meta, &m.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// ---------- Траектории ----------

const trajCols = `t.id, t.user_id, t.session_id, t.role_id, coalesce(r.title,''), t.kind, t.title, t.summary, t.rationale,
	t.match_score, t.breakdown, t.gaps, t.status, t.source, t.created_at, t.updated_at, t.started_at, t.replaced_by, t.uncertainty`

func scanTrajectory(row interface{ Scan(...any) error }) (*domain.Trajectory, error) {
	var t domain.Trajectory
	var sid, rid, repl *string
	if err := row.Scan(&t.ID, &t.UserID, &sid, &rid, &t.RoleTitle, &t.Kind, &t.Title, &t.Summary, &t.Rationale,
		&t.MatchScore, &t.Breakdown, &t.Gaps, &t.Status, &t.Source, &t.CreatedAt, &t.UpdatedAt, &t.StartedAt, &repl, &t.Uncertainty); err != nil {
		return nil, mapErr(err)
	}
	t.SessionID, t.RoleID, t.ReplacedBy = deref(sid), deref(rid), deref(repl)
	return &t, nil
}

func (s *Store) SaveTrajectory(ctx context.Context, t *domain.Trajectory) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error { return insertTrajectory(ctx, tx, t) })
}

// ReplaceProposed атомарно архивирует непринятые траектории пользователя и сохраняет новые:
// при сбое посередине у студента не останется ни пустого списка, ни смеси старых и новых.
func (s *Store) ReplaceProposed(ctx context.Context, userID string, plans []domain.Trajectory) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `UPDATE trajectories SET status='archived', updated_at=now() WHERE user_id=$1 AND status='proposed'`, userID); err != nil {
			return mapErr(err)
		}
		for i := range plans {
			if err := insertTrajectory(ctx, tx, &plans[i]); err != nil {
				return err
			}
		}
		return nil
	})
}

func insertTrajectory(ctx context.Context, tx pgx.Tx, t *domain.Trajectory) error {
	err := tx.QueryRow(ctx, `INSERT INTO trajectories(user_id, session_id, role_id, kind, title, summary, rationale, match_score,
			breakdown, gaps, status, source, started_at, uncertainty) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14) RETURNING id, created_at, updated_at`,
		t.UserID, nullable(t.SessionID), nullable(t.RoleID), t.Kind, t.Title, t.Summary, t.Rationale, t.MatchScore,
		t.Breakdown, nz(t.Gaps), t.Status, t.Source, t.StartedAt, nz(t.Uncertainty)).Scan(&t.ID, &t.CreatedAt, &t.UpdatedAt)
	if err != nil {
		return mapErr(err)
	}
	for i := range t.Steps {
		st := &t.Steps[i]
		st.TrajectoryID = t.ID
		if st.Status == "" {
			st.Status = "todo"
		}
		err := tx.QueryRow(ctx, `INSERT INTO trajectory_steps(trajectory_id, ord, kind, ref_id, title, description, skills,
				week_from, week_to, status, completed_at) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11) RETURNING id`,
			t.ID, st.Order, st.Kind, nullable(st.RefID), st.Title, st.Description, nz(st.Skills), st.WeekFrom, st.WeekTo, st.Status, st.CompletedAt).Scan(&st.ID)
		if err != nil {
			return mapErr(err)
		}
	}
	return nil
}

func (s *Store) GetTrajectory(ctx context.Context, id string) (*domain.Trajectory, error) {
	t, err := scanTrajectory(s.pool.QueryRow(ctx, `SELECT `+trajCols+` FROM trajectories t LEFT JOIN job_roles r ON r.id=t.role_id WHERE t.id=$1`, id))
	if err != nil {
		return nil, err
	}
	t.Steps, err = s.listSteps(ctx, t.ID)
	return t, err
}

func (s *Store) ListTrajectories(ctx context.Context, userID, status string) ([]domain.Trajectory, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+trajCols+` FROM trajectories t LEFT JOIN job_roles r ON r.id=t.role_id
		WHERE t.user_id=$1 AND ($2='' OR t.status=$2) ORDER BY t.created_at DESC`, userID, status)
	if err != nil {
		return nil, err
	}
	var out []domain.Trajectory
	for rows.Next() {
		t, err := scanTrajectory(rows)
		if err != nil {
			rows.Close()
			return nil, err
		}
		out = append(out, *t)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	// шаги всех траекторий — одним запросом, а не по запросу на траекторию
	ids := make([]string, len(out))
	for i := range out {
		ids[i] = out[i].ID
	}
	steps, err := s.listStepsFor(ctx, ids)
	if err != nil {
		return nil, err
	}
	for i := range out {
		out[i].Steps = steps[out[i].ID]
	}
	return out, nil
}

func (s *Store) listStepsFor(ctx context.Context, trajIDs []string) (map[string][]domain.TrajectoryStep, error) {
	out := make(map[string][]domain.TrajectoryStep, len(trajIDs))
	if len(trajIDs) == 0 {
		return out, nil
	}
	rows, err := s.pool.Query(ctx, `SELECT id, trajectory_id, ord, kind, ref_id, title, description, skills, week_from, week_to,
		status, completed_at FROM trajectory_steps WHERE trajectory_id = ANY($1::uuid[]) ORDER BY trajectory_id, ord`, trajIDs)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		st, err := scanStep(rows)
		if err != nil {
			return nil, err
		}
		out[st.TrajectoryID] = append(out[st.TrajectoryID], *st)
	}
	return out, rows.Err()
}

func (s *Store) listSteps(ctx context.Context, trajID string) ([]domain.TrajectoryStep, error) {
	rows, err := s.pool.Query(ctx, `SELECT id, trajectory_id, ord, kind, ref_id, title, description, skills, week_from, week_to,
		status, completed_at FROM trajectory_steps WHERE trajectory_id=$1 ORDER BY ord`, trajID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []domain.TrajectoryStep
	for rows.Next() {
		st, err := scanStep(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *st)
	}
	return out, rows.Err()
}

func scanStep(row pgx.Row) (*domain.TrajectoryStep, error) {
	var st domain.TrajectoryStep
	var ref *string
	if err := row.Scan(&st.ID, &st.TrajectoryID, &st.Order, &st.Kind, &ref, &st.Title, &st.Description, &st.Skills,
		&st.WeekFrom, &st.WeekTo, &st.Status, &st.CompletedAt); err != nil {
		return nil, err
	}
	st.RefID = deref(ref)
	return &st, nil
}

// ReplaceTrajectory атомарно сохраняет перестроенную версию и архивирует старую со ссылкой на новую.
func (s *Store) ReplaceTrajectory(ctx context.Context, oldID string, t *domain.Trajectory) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		// блокируем старую версию: две одновременные перестройки не создадут две «новые»
		var status string
		if err := tx.QueryRow(ctx, `SELECT status FROM trajectories WHERE id=$1 FOR UPDATE`, oldID).Scan(&status); err != nil {
			return mapErr(err)
		}
		if status == "archived" {
			return fmt.Errorf("%w: траектория уже в архиве — перестрой актуальную версию", domain.ErrConflict)
		}
		if err := insertTrajectory(ctx, tx, t); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `UPDATE trajectories SET status='archived', replaced_by=$2, updated_at=now() WHERE id=$1`, oldID, t.ID)
		return mapErr(err)
	})
}

func (s *Store) UpdateTrajectoryStatus(ctx context.Context, id, status string) error {
	// started_at фиксируется при первом принятии: от него считается темп
	tag, err := s.pool.Exec(ctx, `UPDATE trajectories SET status=$2, updated_at=now(),
		started_at = CASE WHEN $2='active' THEN coalesce(started_at, now()) ELSE started_at END WHERE id=$1`, id, status)
	if err != nil {
		return mapErr(err)
	}
	if tag.RowsAffected() == 0 {
		return domain.ErrNotFound
	}
	return nil
}

func (s *Store) GetStep(ctx context.Context, stepID string) (*domain.TrajectoryStep, string, error) {
	var st domain.TrajectoryStep
	var ref *string
	var owner string
	err := s.pool.QueryRow(ctx, `SELECT s.id, s.trajectory_id, s.ord, s.kind, s.ref_id, s.title, s.description, s.skills,
		s.week_from, s.week_to, s.status, s.completed_at, t.user_id FROM trajectory_steps s JOIN trajectories t ON t.id=s.trajectory_id
		WHERE s.id=$1`, stepID).Scan(&st.ID, &st.TrajectoryID, &st.Order, &st.Kind, &ref, &st.Title, &st.Description, &st.Skills,
		&st.WeekFrom, &st.WeekTo, &st.Status, &st.CompletedAt, &owner)
	if err != nil {
		return nil, "", mapErr(err)
	}
	st.RefID = deref(ref)
	return &st, owner, nil
}

func (s *Store) UpdateStepStatus(ctx context.Context, stepID, status string) error {
	var completed *time.Time
	if status == "done" {
		now := time.Now()
		completed = &now
	}
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `UPDATE trajectory_steps SET status=$2, completed_at=$3 WHERE id=$1`, stepID, status, completed); err != nil {
			return mapErr(err)
		}
		_, err := tx.Exec(ctx, `UPDATE trajectories SET updated_at=now() WHERE id=(SELECT trajectory_id FROM trajectory_steps WHERE id=$1)`, stepID)
		return mapErr(err)
	})
}
