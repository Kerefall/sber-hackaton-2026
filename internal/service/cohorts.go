package service

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/pulse/career-assistant/internal/domain"
	"github.com/pulse/career-assistant/internal/storage"
)

type RetentionPoint struct {
	Week    int     `json:"week"` // недель после регистрации
	Active  int     `json:"active"`
	Rate    float64 `json:"rate"`
	Partial bool    `json:"partial,omitempty"` // неделя ещё идёт
}

type CohortStep struct {
	Step  string  `json:"step"`
	Count int     `json:"count"`
	Rate  float64 `json:"rate"`
}

type CohortView struct {
	Week      string           `json:"week"` // понедельник недели регистрации (МСК)
	Size      int              `json:"size"`
	Retention []RetentionPoint `json:"retention"`
	Funnel    []CohortStep     `json:"funnel"`
}

type WeeklyActiveView struct {
	Week      string `json:"week"`
	Active    int    `json:"active"`
	New       int    `json:"new"`
	Returning int    `json:"returning"`
}

type CohortReport struct {
	Weeks        int                `json:"weeks"`
	Cohorts      []CohortView       `json:"cohorts"`
	WeeklyActive []WeeklyActiveView `json:"weekly_active"`
	// средневзвешенное удержание по когортам, у которых неделя N уже завершилась
	RetentionW1 *float64 `json:"retention_w1"`
	RetentionW4 *float64 `json:"retention_w4"`
	Summary     string   `json:"summary"`
	Activity    string   `json:"activity_definition"`
}

func rate(n, of int) float64 {
	if of == 0 {
		return 0
	}
	return round2(float64(n) / float64(of))
}

// weightedRetention — доля вернувшихся на неделе k среди когорт, где неделя k уже завершилась.
func weightedRetention(cs []storage.CohortRow, k int) *float64 {
	active, size := 0, 0
	for _, c := range cs {
		if len(c.Active) > k+1 { // последняя неделя в Active — текущая, она ещё идёт
			active += c.Active[k]
			size += c.Size
		}
	}
	if size == 0 {
		return nil
	}
	r := rate(active, size)
	return &r
}

// CohortAnalytics — когорты по неделе регистрации: удержание по неделям и воронка, плюс активные по неделям.
func (s *Service) CohortAnalytics(ctx context.Context, weeks int) (*CohortReport, error) {
	if weeks == 0 {
		weeks = 12
	}
	if weeks < 1 || weeks > 52 {
		return nil, fmt.Errorf("%w: weeks — от 1 до 52", domain.ErrValidation)
	}
	now := time.Now()
	rows, err := s.store.Cohorts(ctx, now, weeks)
	if err != nil {
		return nil, err
	}
	wa, err := s.store.WeeklyActive(ctx, now, weeks)
	if err != nil {
		return nil, err
	}
	rep := &CohortReport{Weeks: weeks, Cohorts: []CohortView{}, WeeklyActive: []WeeklyActiveView{},
		RetentionW1: weightedRetention(rows, 1), RetentionW4: weightedRetention(rows, 4),
		Activity: "Активен на неделе — написал ассистенту, прошёл шаг плана, оценил рекомендацию, проверил навык, " +
			"репетировал собеседование, записал итог или записался на мероприятие."}
	total := 0
	for _, c := range rows {
		total += c.Size
		v := CohortView{Week: c.Week.Format("2006-01-02"), Size: c.Size, Retention: []RetentionPoint{}}
		for i, n := range c.Active {
			v.Retention = append(v.Retention, RetentionPoint{Week: i, Active: n, Rate: rate(n, c.Size), Partial: i == len(c.Active)-1})
		}
		for _, st := range []struct {
			name string
			n    int
		}{{"started_dialog", c.StartedDialog}, {"got_plans", c.GotPlans}, {"accepted_plan", c.AcceptedPlan},
			{"completed_step", c.CompletedStep}, {"skill_checked", c.SkillChecked}, {"outcome", c.Outcome}} {
			v.Funnel = append(v.Funnel, CohortStep{Step: st.name, Count: st.n, Rate: rate(st.n, c.Size)})
		}
		rep.Cohorts = append(rep.Cohorts, v)
	}
	for _, w := range wa {
		rep.WeeklyActive = append(rep.WeeklyActive, WeeklyActiveView{Week: w.Week.Format("2006-01-02"), Active: w.Active, New: w.New, Returning: w.Returned})
	}
	var parts []string
	parts = append(parts, fmt.Sprintf("За %d %s зарегистрировалось %d %s в %d %s.", weeks, plural(weeks, "неделю", "недели", "недель"),
		total, plural(total, "студент", "студента", "студентов"), len(rows), plural(len(rows), "когорте", "когортах", "когортах")))
	pct := func(f *float64) string { return fmt.Sprintf("%.0f%%", *f*100) }
	switch {
	case rep.RetentionW1 != nil && rep.RetentionW4 != nil:
		parts = append(parts, fmt.Sprintf("Возвращаются через неделю — %s, через месяц — %s.", pct(rep.RetentionW1), pct(rep.RetentionW4)))
	case rep.RetentionW1 != nil:
		parts = append(parts, fmt.Sprintf("Возвращаются через неделю — %s; для удержания за месяц данных пока мало.", pct(rep.RetentionW1)))
	default:
		parts = append(parts, "Удержание станет видно, когда у первой когорты пройдёт полная неделя.")
	}
	if len(rep.WeeklyActive) > 0 {
		last := rep.WeeklyActive[len(rep.WeeklyActive)-1]
		parts = append(parts, fmt.Sprintf("На этой неделе активны %d (новых %d, вернувшихся %d).", last.Active, last.New, last.Returning))
	}
	rep.Summary = strings.Join(parts, " ")
	return rep, nil
}
