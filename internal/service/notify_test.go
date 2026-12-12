package service

import (
	"strings"
	"testing"
	"time"

	"github.com/pulse/career-assistant/internal/domain"
	"github.com/pulse/career-assistant/internal/matching"
)

func TestMondayOf(t *testing.T) {
	msk, _ := time.LoadLocation("Europe/Moscow")
	// воскресенье 23:30 по Москве — ещё прошлая неделя
	sun := time.Date(2026, 12, 13, 23, 30, 0, 0, msk)
	if got := mondayOf(sun).Format("2006-01-02"); got != "2026-12-07" {
		t.Errorf("sunday: %s", got)
	}
	mon := time.Date(2026, 12, 14, 0, 10, 0, 0, msk)
	if got := mondayOf(mon).Format("2006-01-02"); got != "2026-12-14" {
		t.Errorf("monday: %s", got)
	}
}

func TestBuildDigest(t *testing.T) {
	now := time.Now()
	role := domain.JobRole{ID: "r1", Title: "Аналитик", Skills: []domain.RequiredSkill{{Skill: "sql", Level: 2, Weight: 1}}}
	cat := matching.NewCatalog(
		[]domain.Skill{{ID: "sql", Name: "SQL"}},
		[]domain.JobRole{role}, nil,
		[]domain.Event{
			{ID: "e-mine", Title: "Моя встреча", StartsAt: now.Add(48 * time.Hour), RoleIDs: []string{"r1"}},
			{ID: "e-rec", Title: "Рекомендованная", StartsAt: now.Add(5 * 24 * time.Hour), RoleIDs: []string{"r1"}},
			{ID: "e-far", Title: "Далёкая", StartsAt: now.Add(40 * 24 * time.Hour), RoleIDs: []string{"r1"}},
			{ID: "e-other", Title: "Чужая роль", StartsAt: now.Add(24 * time.Hour), RoleIDs: []string{"r9"}},
		},
		[]domain.Vacancy{
			{ID: "v-new", Title: "Стажёр", Company: "Банк", RoleID: "r1", Level: "internship", IsActive: true, PublishedAt: now.Add(-24 * time.Hour),
				Skills: []domain.RequiredSkill{{Skill: "sql", Level: 2, Weight: 1}}},
			{ID: "v-old", Title: "Старая", Company: "Ритейл", RoleID: "r1", IsActive: true, PublishedAt: now.Add(-30 * 24 * time.Hour),
				Skills: []domain.RequiredSkill{{Skill: "sql", Level: 2, Weight: 1}}},
		})
	started := now.Add(-15 * 24 * time.Hour) // третья неделя
	traj := domain.Trajectory{ID: "t1", RoleID: "r1", Title: "Ближайший шаг: Аналитик", Status: "active", StartedAt: &started, Steps: []domain.TrajectoryStep{
		{ID: "s1", Kind: domain.StepCourse, Title: "Курс 1", WeekFrom: 1, WeekTo: 1, Status: "in_progress"},
		{ID: "s2", Kind: domain.StepCourse, Title: "Курс 2", WeekFrom: 3, WeekTo: 4, Status: "todo"},
		{ID: "s3", Kind: domain.StepAction, Title: "Проект", WeekFrom: 5, WeekTo: 7, Status: "todo"},
		{ID: "s4", Kind: domain.StepCourse, Title: "Сделано", WeekFrom: 1, WeekTo: 1, Status: "done"},
	}}
	s := &Service{}
	s.enrich(cat, &traj)
	at := now.Add(48 * time.Hour)
	regs := []domain.EventRegistration{{EventID: "e-mine", EventTitle: "Моя встреча", EventStartsAt: &at, Status: "registered"}}
	d := buildDigest(cat, &domain.StudentProfile{}, map[string]float64{"sql": 2}, []domain.Trajectory{traj}, regs, now)

	var steps []string
	for _, st := range d.ThisWeek {
		steps = append(steps, st.Title)
		if st.Title == "Курс 1" && !st.Overdue {
			t.Error("course 1 must be overdue")
		}
	}
	if strings.Join(steps, ",") != "Курс 1,Курс 2" {
		t.Errorf("this week: %v", steps)
	}
	if len(d.Events) != 2 || d.Events[0].ID != "e-mine" || !d.Events[0].Registered || d.Events[1].ID != "e-rec" || d.Events[1].Registered {
		t.Errorf("events: %+v", d.Events)
	}
	if len(d.NewVacancies) != 1 || d.NewVacancies[0].ID != "v-new" {
		t.Errorf("vacancies: %+v", d.NewVacancies)
	}
	for _, want := range []string{"пройдено 25%", "• (задерживается) Курс 1", "Моя встреча", "(ты записан)", "(можно записаться)", "Стажёр — Банк"} {
		if !strings.Contains(d.Text, want) {
			t.Errorf("text has no %q:\n%s", want, d.Text)
		}
	}
}
