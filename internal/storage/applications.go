package storage

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/pulse/career-assistant/internal/domain"
)

// StatusChange — запись в истории отклика.
type StatusChange struct {
	Status string    `json:"status"`
	At     time.Time `json:"at"`
}

// Application — отклик студента на вакансию (платформы или внешнюю).
type Application struct {
	ID              string         `json:"id"`
	UserID          string         `json:"-"`
	VacancyID       string         `json:"vacancy_id,omitempty"`
	RoleID          string         `json:"role_id,omitempty"`
	Company         string         `json:"company"`
	Title           string         `json:"title"`
	URL             string         `json:"url,omitempty"`
	Kind            string         `json:"kind"` // internship | job
	Status          string         `json:"status"`
	History         []StatusChange `json:"history"`
	StatusChangedAt time.Time      `json:"status_changed_at"`
	AppliedOn       *time.Time     `json:"applied_on,omitempty"`
	NextStep        string         `json:"next_step"`
	NextStepAt      *time.Time     `json:"next_step_at,omitempty"`
	Note            string         `json:"note"`
	OutcomeKinds    []string       `json:"-"`
	CreatedAt       time.Time      `json:"created_at"`
	UpdatedAt       time.Time      `json:"updated_at"`
}

const applicationCols = `id, user_id, coalesce(vacancy_id::text, ''), coalesce(role_id::text, ''), company, title, url, kind,
	status, history, status_changed_at, applied_on, next_step, next_step_at, note, outcome_kinds, created_at, updated_at`

func scanApplication(row pgx.Row) (*Application, error) {
	var a Application
	var hist []byte
	if err := row.Scan(&a.ID, &a.UserID, &a.VacancyID, &a.RoleID, &a.Company, &a.Title, &a.URL, &a.Kind, &a.Status, &hist,
		&a.StatusChangedAt, &a.AppliedOn, &a.NextStep, &a.NextStepAt, &a.Note, &a.OutcomeKinds, &a.CreatedAt, &a.UpdatedAt); err != nil {
		return nil, mapErr(err)
	}
	if err := json.Unmarshal(hist, &a.History); err != nil || a.History == nil {
		a.History = []StatusChange{}
	}
	return &a, nil
}

func (s *Store) AddApplication(ctx context.Context, a *Application) error {
	hist, _ := json.Marshal(nz(a.History))
	got, err := scanApplication(s.pool.QueryRow(ctx, `INSERT INTO applications(user_id, vacancy_id, role_id, company, title, url,
		kind, status, history, applied_on, next_step, next_step_at, note, outcome_kinds)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14) RETURNING `+applicationCols,
		a.UserID, nullable(a.VacancyID), nullable(a.RoleID), a.Company, a.Title, a.URL, a.Kind, a.Status, hist,
		a.AppliedOn, a.NextStep, a.NextStepAt, a.Note, nz(a.OutcomeKinds)))
	if err != nil {
		return err
	}
	*a = *got
	return nil
}

func (s *Store) ListApplications(ctx context.Context, userID string) ([]Application, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+applicationCols+` FROM applications WHERE user_id = $1 ORDER BY updated_at DESC`, userID)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	out := []Application{}
	for rows.Next() {
		a, err := scanApplication(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *a)
	}
	return out, mapErr(rows.Err())
}

func (s *Store) CountApplications(ctx context.Context, userID string) (int, error) {
	var n int
	err := s.pool.QueryRow(ctx, `SELECT count(*) FROM applications WHERE user_id = $1`, userID).Scan(&n)
	return n, mapErr(err)
}

// UpdateApplication меняет отклик под блокировкой строки: fn получает текущее состояние и правит его.
// Чужой отклик — ErrNotFound.
func (s *Store) UpdateApplication(ctx context.Context, userID, id string, fn func(a *Application) error) (*Application, error) {
	var out *Application
	err := pgx.BeginTxFunc(ctx, s.pool, pgx.TxOptions{}, func(tx pgx.Tx) error {
		a, err := scanApplication(tx.QueryRow(ctx, `SELECT `+applicationCols+` FROM applications WHERE id = $1 AND user_id = $2 FOR UPDATE`, id, userID))
		if err != nil {
			return err
		}
		prev := a.Status
		if err := fn(a); err != nil {
			return err
		}
		changed := a.StatusChangedAt
		if a.Status != prev {
			changed = time.Now()
		}
		hist, _ := json.Marshal(nz(a.History))
		out, err = scanApplication(tx.QueryRow(ctx, `UPDATE applications SET company=$3, title=$4, url=$5, kind=$6, status=$7,
			history=$8, status_changed_at=$9, applied_on=$10, next_step=$11, next_step_at=$12, note=$13, outcome_kinds=$14,
			role_id=$15, updated_at=now() WHERE id=$1 AND user_id=$2 RETURNING `+applicationCols,
			id, userID, a.Company, a.Title, a.URL, a.Kind, a.Status, hist, changed, a.AppliedOn, a.NextStep, a.NextStepAt,
			a.Note, nz(a.OutcomeKinds), nullable(a.RoleID)))
		return err
	})
	if err != nil {
		return nil, mapErr(err)
	}
	return out, nil
}

// UnclaimApplicationOutcome снимает отметку «итог записан», если записать итог не удалось, —
// тогда следующее изменение отклика попробует снова.
func (s *Store) UnclaimApplicationOutcome(ctx context.Context, id, kind string) error {
	_, err := s.pool.Exec(ctx, `UPDATE applications SET outcome_kinds = array_remove(outcome_kinds, $2) WHERE id = $1`, id, kind)
	return mapErr(err)
}

func (s *Store) DeleteApplication(ctx context.Context, userID, id string) error {
	tag, err := s.pool.Exec(ctx, `DELETE FROM applications WHERE id = $1 AND user_id = $2`, id, userID)
	if err != nil {
		return mapErr(err)
	}
	if tag.RowsAffected() == 0 {
		return domain.ErrNotFound
	}
	return nil
}

// ApplicationsWithStepBetween — отклики, у которых следующий шаг назначен на [from, to).
func (s *Store) ApplicationsWithStepBetween(ctx context.Context, from, to time.Time) ([]Application, error) {
	return s.queryApplications(ctx, `SELECT `+applicationCols+` FROM applications
		WHERE next_step_at >= $1 AND next_step_at < $2 AND status NOT IN ('accepted', 'rejected', 'withdrawn')
		ORDER BY next_step_at LIMIT 5000`, from, to)
}

// ApplicationsWaiting — отклики в статусе «отправлен» без движения с момента before.
func (s *Store) ApplicationsWaiting(ctx context.Context, before time.Time) ([]Application, error) {
	return s.queryApplications(ctx, `SELECT `+applicationCols+` FROM applications
		WHERE status = 'applied' AND status_changed_at < $1 AND (next_step_at IS NULL OR next_step_at < now())
		  AND NOT EXISTS (SELECT 1 FROM notifications n WHERE n.ref_kind = 'application' AND n.ref_id = applications.id::text
		                  AND n.kind = 'application_followup' AND n.created_at >= applications.status_changed_at)
		ORDER BY status_changed_at LIMIT 5000`, before)
}

func (s *Store) queryApplications(ctx context.Context, sql string, args ...any) ([]Application, error) {
	rows, err := s.pool.Query(ctx, sql, args...)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	out := []Application{}
	for rows.Next() {
		a, err := scanApplication(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *a)
	}
	return out, mapErr(rows.Err())
}

// ApplicationStats — воронка откликов по всем студентам. Этап считается пройденным, если отклик
// когда-либо был в этом статусе (по истории), а не только сейчас.
type ApplicationStats struct {
	Applications   int      `json:"applications"`
	Students       int      `json:"students"`
	Applied        int      `json:"applied"`
	Interview      int      `json:"interview"`
	Offer          int      `json:"offer"`
	Accepted       int      `json:"accepted"`
	Rejected       int      `json:"rejected"`
	Withdrawn      int      `json:"withdrawn"`
	ViaPlatform    int      `json:"via_platform"`
	MedianDaysResp *float64 `json:"median_days_to_response"` // от отклика до собеседования или отказа
}

type CompanyStat struct {
	Company      string `json:"company"`
	Applications int    `json:"applications"`
	Interviews   int    `json:"interviews"`
	Offers       int    `json:"offers"`
}

func (s *Store) ApplicationStats(ctx context.Context) (*ApplicationStats, []CompanyStat, error) {
	// reached($n) — отклик когда-либо был в одном из статусов массива $n
	reached := func(n int) string {
		return fmt.Sprintf(`EXISTS (SELECT 1 FROM jsonb_array_elements(history) h WHERE h->>'status' = ANY($%d))`, n)
	}
	st := &ApplicationStats{}
	err := s.pool.QueryRow(ctx, `
WITH x AS (
  SELECT a.*,
    (SELECT min((h->>'at')::timestamptz) FROM jsonb_array_elements(a.history) h WHERE h->>'status' = 'applied') AS applied_at,
    (SELECT min((h->>'at')::timestamptz) FROM jsonb_array_elements(a.history) h
      WHERE h->>'status' IN ('interview', 'offer', 'accepted', 'rejected')) AS resp_at
  FROM applications a
)
SELECT count(*), count(DISTINCT user_id),
  count(*) FILTER (WHERE `+reached(1)+`),
  count(*) FILTER (WHERE `+reached(2)+`),
  count(*) FILTER (WHERE `+reached(3)+`),
  count(*) FILTER (WHERE status = 'accepted'),
  count(*) FILTER (WHERE status = 'rejected'),
  count(*) FILTER (WHERE status = 'withdrawn'),
  count(*) FILTER (WHERE vacancy_id IS NOT NULL),
  percentile_cont(0.5) WITHIN GROUP (ORDER BY extract(epoch FROM resp_at - applied_at) / 86400)
    FILTER (WHERE resp_at IS NOT NULL AND applied_at IS NOT NULL AND resp_at >= applied_at)
FROM x`, sentStatuses, interviewStatuses, offerStatuses).Scan(&st.Applications, &st.Students, &st.Applied,
		&st.Interview, &st.Offer, &st.Accepted, &st.Rejected, &st.Withdrawn, &st.ViaPlatform, &st.MedianDaysResp)
	if err != nil {
		return nil, nil, mapErr(err)
	}
	rows, err := s.pool.Query(ctx, `SELECT company, count(*), count(*) FILTER (WHERE `+reached(1)+`),
		count(*) FILTER (WHERE `+reached(2)+`)
		FROM applications WHERE company <> '' GROUP BY company ORDER BY count(*) DESC, company LIMIT 20`,
		interviewStatuses, offerStatuses)
	if err != nil {
		return nil, nil, mapErr(err)
	}
	defer rows.Close()
	companies := []CompanyStat{}
	for rows.Next() {
		var c CompanyStat
		if err := rows.Scan(&c.Company, &c.Applications, &c.Interviews, &c.Offers); err != nil {
			return nil, nil, mapErr(err)
		}
		companies = append(companies, c)
	}
	return st, companies, mapErr(rows.Err())
}

// Этапы воронки: отклик, дошедший до оффера, прошёл и собеседование, даже если его не отмечали.
var (
	sentStatuses      = []string{"applied", "interview", "offer", "accepted", "rejected"}
	interviewStatuses = []string{"interview", "offer", "accepted"}
	offerStatuses     = []string{"offer", "accepted"}
)
