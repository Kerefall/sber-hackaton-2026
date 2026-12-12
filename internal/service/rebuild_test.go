package service

import (
	"strings"
	"testing"
	"time"

	"github.com/pulse/career-assistant/internal/domain"
	"github.com/pulse/career-assistant/internal/matching"
)

func activeTraj(startedWeeksAgo int, steps ...domain.TrajectoryStep) *domain.Trajectory {
	at := time.Now().Add(-time.Duration(startedWeeksAgo) * 7 * 24 * time.Hour).Add(-time.Hour)
	return &domain.Trajectory{Status: "active", StartedAt: &at, Steps: steps}
}

func TestComputePace(t *testing.T) {
	now := time.Now()
	course := func(from, to int, status string) domain.TrajectoryStep {
		return domain.TrajectoryStep{Kind: domain.StepCourse, WeekFrom: from, WeekTo: to, Status: status}
	}
	cases := []struct {
		name   string
		t      *domain.Trajectory
		status string
		behind int
	}{
		{"fresh", activeTraj(0, course(1, 2, "todo")), "not_started", 0},
		{"on track", activeTraj(1, course(1, 2, "done"), course(2, 4, "in_progress")), "on_track", 0},
		{"behind 4w", activeTraj(5, course(1, 2, "in_progress"), course(3, 5, "todo")), "behind", 5},
		{"slightly late", activeTraj(2, course(1, 2, "in_progress"), course(3, 5, "todo")), "behind", 2},
		{"ahead", activeTraj(0, course(1, 2, "done"), course(3, 5, "done"), course(6, 8, "todo")), "ahead", 0},
		{"finished", activeTraj(3, course(1, 2, "done"), course(3, 4, "skipped")), "finished", 0},
		{"event past is not lag", activeTraj(3, domain.TrajectoryStep{Kind: domain.StepEvent, WeekFrom: 1, WeekTo: 1}, course(3, 6, "in_progress")), "on_track", 0},
	}
	for _, c := range cases {
		p := computePace(c.t, now)
		if p == nil || p.Status != c.status || p.WeeksBehind != c.behind {
			t.Errorf("%s: %+v, want %s/%d", c.name, p, c.status, c.behind)
		}
	}
	if computePace(&domain.Trajectory{Status: "proposed"}, now) != nil {
		t.Error("pace only for active trajectories")
	}
}

func TestRebuildPlan(t *testing.T) {
	cat := compareCatalog()
	p := &domain.StudentProfile{WeeklyHours: 4}
	skills := map[string]float64{}
	ranked := matching.RankRolesWith(cat, p, skills, nil)
	var role matching.RoleMatch
	for _, m := range ranked {
		if len(m.Gaps) >= 2 {
			role = m
			break
		}
	}
	fresh := matching.RuleBasedPlan(cat, matching.Candidate{
		Pick:    matching.Pick{RoleMatch: role, Kind: domain.TrajectoryNearest},
		Courses: matching.PickCourses(cat, role.Gaps, "", 4),
	}, p)
	if len(fresh.Steps) < 3 {
		t.Fatalf("fixture too small: %+v", fresh.Steps)
	}
	// студент прошёл «примерить роль», начал первый курс и отстал на 6 недель
	old := activeTraj(6)
	old.RoleID, old.Kind, old.Source, old.Summary = role.RoleID, domain.TrajectoryNearest, "llm", "Персональный текст"
	for i, st := range fresh.Steps {
		st.ID = "s" + string(rune('a'+i))
		st.Status = "todo"
		old.Steps = append(old.Steps, st)
	}
	old.Steps[0].Status = "done"
	var startedCourse string
	for i := range old.Steps {
		if old.Steps[i].Kind == domain.StepCourse {
			old.Steps[i].Status = "in_progress"
			startedCourse = old.Steps[i].RefID
			break
		}
	}
	nt, res := rebuildPlan(cat, p, skills, old, role, time.Now())

	if nt.Steps[0].Status != "done" || nt.Steps[0].WeekFrom != 0 {
		t.Errorf("done step must stay first as history: %+v", nt.Steps[0])
	}
	if nt.Steps[1].RefID != startedCourse || nt.Steps[1].Status != "in_progress" || nt.Steps[1].WeekFrom != 1 {
		t.Errorf("started course must continue from week 1: %+v", nt.Steps[1])
	}
	seen := map[string]int{}
	for i, st := range nt.Steps {
		if st.Order != i+1 || st.ID != "" {
			t.Errorf("step %d: order=%d id=%q", i, st.Order, st.ID)
		}
		if st.RefID != "" {
			seen[st.RefID]++
		}
		if strings.HasPrefix(st.Title, "Примерить роль") && st.Status != "done" {
			t.Error("try-on step must not repeat for the same role")
		}
	}
	for ref, n := range seen {
		if n > 1 {
			t.Errorf("duplicate step %s", ref)
		}
	}
	if nt.StartedAt == nil || time.Since(*nt.StartedAt) > time.Minute || nt.Status != "active" {
		t.Errorf("new version must restart the clock: %v %s", nt.StartedAt, nt.Status)
	}
	if nt.Summary != "Персональный текст" || nt.Source != "mixed" {
		t.Errorf("LLM text must survive for the same role: %q %s", nt.Summary, nt.Source)
	}
	if res.WeeksBefore == 0 || res.WeeksAfter == 0 || len(res.Kept) != 2 || len(res.Added) == 0 || !strings.Contains(res.Summary, "сохранено (1 шаг)") {
		t.Errorf("result: %+v", res)
	}
	if computePace(nt, time.Now()).Status == "behind" {
		t.Error("rebuilt plan must not be behind")
	}
}

func TestRebuildChangeRoleDropsUnrelatedCourse(t *testing.T) {
	cat := compareCatalog()
	p := &domain.StudentProfile{WeeklyHours: 6}
	ranked := matching.RankRolesWith(cat, p, map[string]float64{}, nil)
	if len(ranked) < 2 {
		t.Skip("fixture needs two roles")
	}
	from, to := ranked[0], ranked[1]
	gapSet := map[string]bool{}
	for _, g := range to.Gaps {
		gapSet[g.Skill] = true
	}
	old := activeTraj(2,
		domain.TrajectoryStep{Kind: domain.StepCourse, RefID: "unrelated", Title: "Чужой курс", Skills: []string{"no_such_skill"}, Status: "in_progress", WeekFrom: 1, WeekTo: 3},
	)
	old.RoleID, old.Kind = from.RoleID, domain.TrajectoryNearest
	nt, res := rebuildPlan(cat, p, map[string]float64{}, old, to, time.Now())
	for _, st := range nt.Steps {
		if st.RefID == "unrelated" {
			t.Errorf("unrelated started course carried to another role: %+v", st)
		}
	}
	if !contains(res.Removed, "Чужой курс") {
		t.Errorf("removed: %v", res.Removed)
	}
}
