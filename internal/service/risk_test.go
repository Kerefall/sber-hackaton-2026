package service

import (
	"testing"
	"time"

	"github.com/pulse/career-assistant/internal/domain"
	"github.com/pulse/career-assistant/internal/storage"
)

func TestAssessRisk(t *testing.T) {
	now := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)
	days := func(n int) time.Time { return now.Add(-time.Duration(n) * 24 * time.Hour) }
	started := days(42) // 7-я неделя
	plan := func(done bool) []domain.Trajectory {
		st := "todo"
		if done {
			st = "done"
		}
		return []domain.Trajectory{{ID: "t1", Title: "Аналитик", Status: "active", StartedAt: &started, Steps: []domain.TrajectoryStep{
			{Kind: domain.StepCourse, WeekFrom: 1, WeekTo: 2, Status: st},
			{Kind: domain.StepCourse, WeekFrom: 2, WeekTo: 3, Status: "todo"},
			{Kind: domain.StepCourse, WeekFrom: 9, WeekTo: 10, Status: "todo"},
		}}}
	}
	base := storage.RiskFacts{UserID: "u", RegisteredAt: days(60), LastActivity: days(1), ActiveTraj: 1, EverAccepted: true}
	score := 1.8

	cases := []struct {
		name  string
		f     func(f *storage.RiskFacts)
		trajs []domain.Trajectory
		level string
		codes []string
	}{
		{"всё хорошо", func(f *storage.RiskFacts) {}, nil, "", nil},
		{"забросил план на месяц и отстаёт", func(f *storage.RiskFacts) { f.LastActivity = days(35) }, plan(true), RiskHigh, []string{"inactive", "behind"}},
		{"две недели тишины", func(f *storage.RiskFacts) { f.LastActivity = days(15) }, nil, RiskMedium, []string{"inactive"}},
		{"план принят и не начат", func(f *storage.RiskFacts) {}, plan(false), RiskHigh, []string{"behind", "stalled"}},
		{"тревожные сообщения", func(f *storage.RiskFacts) { f.OpenFlags, f.FlagCategories = 1, []string{"self_harm"} }, nil, RiskHigh, []string{"distress"}},
		{"нашёл работу — пропуски не тревожат", func(f *storage.RiskFacts) { f.LastActivity, f.HasJob = days(35), true }, plan(false), "", nil},
		{"нашёл работу, но тревожные сообщения", func(f *storage.RiskFacts) { f.HasJob, f.OpenFlags = true, 1 }, nil, RiskHigh, []string{"distress"}},
		{"пропускает мероприятия", func(f *storage.RiskFacts) { f.NoShows60d = 2 }, nil, RiskMedium, []string{"no_show"}},
		{"не выбрал план", func(f *storage.RiskFacts) {
			f.ActiveTraj, f.EverAccepted, f.UserMessages, f.LastActivity = 0, false, 5, days(10)
		}, nil, RiskLow, []string{"no_plan"}},
		{"новичок без плана — не сигнал", func(f *storage.RiskFacts) {
			f.ActiveTraj, f.EverAccepted, f.UserMessages, f.RegisteredAt, f.LastActivity = 0, false, 5, days(3), days(3)
		}, nil, "", nil},
		{"без плана тишина — не «забросил»", func(f *storage.RiskFacts) { f.ActiveTraj, f.LastActivity = 0, days(40) }, nil, "", nil},
		{"слабое собеседование", func(f *storage.RiskFacts) { f.LastInterview = &score }, nil, RiskLow, []string{"interview_low"}},
	}
	for _, c := range cases {
		f := base
		c.f(&f)
		r := assessRisk(f, c.trajs, now)
		var codes []string
		for _, s := range r.Signals {
			codes = append(codes, s.Code)
		}
		if r.Level != c.level || len(codes) != len(c.codes) {
			t.Errorf("%s: уровень %q, сигналы %v; ожидали %q, %v", c.name, r.Level, codes, c.level, c.codes)
			continue
		}
		for i := range codes {
			if codes[i] != c.codes[i] {
				t.Errorf("%s: сигналы %v, ожидали %v", c.name, codes, c.codes)
			}
		}
		if c.level != "" && r.Suggestion == "" {
			t.Errorf("%s: нет рекомендации", c.name)
		}
	}
}

func TestRiskAckHidesUntilNewReason(t *testing.T) {
	now := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)
	acked := now.Add(-3 * 24 * time.Hour)
	f := storage.RiskFacts{UserID: "u", RegisteredAt: now.Add(-90 * 24 * time.Hour), LastActivity: now.Add(-16 * 24 * time.Hour),
		ActiveTraj: 1, EverAccepted: true, AckedAt: &acked, AckSignals: []string{"inactive:medium"}}
	if r := assessRisk(f, nil, now); !r.Hidden || r.Ack == nil {
		t.Fatalf("после отметки студент скрыт: %+v", r)
	}
	f.NoShows60d = 2 // новая причина
	if r := assessRisk(f, nil, now); r.Hidden {
		t.Fatal("новая причина снова показывает студента")
	}
	f.NoShows60d = 0
	f.LastActivity = now.Add(-31 * 24 * time.Hour) // уровень вырос до high
	if r := assessRisk(f, nil, now); r.Hidden {
		t.Fatal("рост уровня снова показывает студента")
	}
	f.LastActivity = now.Add(-16 * 24 * time.Hour)
	old := now.Add(-15 * 24 * time.Hour)
	f.AckedAt = &old
	if r := assessRisk(f, nil, now); r.Hidden {
		t.Fatal("отметка действует две недели")
	}
}
