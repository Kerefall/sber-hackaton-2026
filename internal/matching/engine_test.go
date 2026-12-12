package matching

import (
	"testing"
	"time"

	"github.com/pulse/career-assistant/internal/domain"
)

func testCatalog() *Catalog {
	skills := []domain.Skill{
		{ID: "sql", Name: "SQL", Category: domain.SkillHard, Aliases: []string{"базы данных"}},
		{ID: "python", Name: "Python", Category: domain.SkillHard, Aliases: []string{"питон"}},
		{ID: "figma", Name: "Figma", Category: domain.SkillHard},
		{ID: "communication", Name: "Коммуникация", Category: domain.SkillSoft, Aliases: []string{"общение"}},
	}
	roles := []domain.JobRole{
		{ID: "r1", Title: "Аналитик данных", Area: "data", Tags: []string{"анализ данных", "математика"}, Values: []string{"удалённая работа"},
			Skills: []domain.RequiredSkill{{Skill: "sql", Level: 3, Weight: 1}, {Skill: "python", Level: 2, Weight: 0.7}}},
		{ID: "r2", Title: "UX-дизайнер", Area: "design", Tags: []string{"дизайн", "творчество"}, Values: []string{"творчество"},
			Skills: []domain.RequiredSkill{{Skill: "figma", Level: 3, Weight: 1}, {Skill: "communication", Level: 3, Weight: 0.6}}},
		{ID: "r3", Title: "Data Engineer", Area: "data", Tags: []string{"анализ данных", "программирование"},
			Skills: []domain.RequiredSkill{{Skill: "python", Level: 3, Weight: 1}, {Skill: "sql", Level: 3, Weight: 1}}},
	}
	courses := []domain.Course{
		{ID: "c1", Title: "SQL", IsActive: true, DurationHours: 20, Format: "online", Skills: []domain.CourseSkill{{Skill: "sql", Gain: 2}}},
		{ID: "c2", Title: "Python", IsActive: true, DurationHours: 30, Format: "online", Skills: []domain.CourseSkill{{Skill: "python", Gain: 2}}},
		{ID: "c3", Title: "Figma", IsActive: true, DurationHours: 20, Format: "offline", Skills: []domain.CourseSkill{{Skill: "figma", Gain: 2}}},
		{ID: "c4", Title: "Old", IsActive: false, DurationHours: 1, Skills: []domain.CourseSkill{{Skill: "sql", Gain: 5}}},
	}
	events := []domain.Event{
		{ID: "e1", Title: "Митап аналитиков", StartsAt: time.Now().Add(72 * time.Hour), RoleIDs: []string{"r1"}},
		{ID: "e2", Title: "Прошедшее", StartsAt: time.Now().Add(-72 * time.Hour), RoleIDs: []string{"r1"}},
	}
	vacancies := []domain.Vacancy{
		{ID: "v1", Title: "Стажёр-аналитик", RoleID: "r1", IsActive: true, Level: "internship", Skills: []domain.RequiredSkill{{Skill: "sql", Level: 2, Weight: 1}}},
	}
	return NewCatalog(skills, roles, courses, events, vacancies)
}

func TestNormalizeSkill(t *testing.T) {
	c := testCatalog()
	for in, want := range map[string]string{"SQL": "sql", "  Питон ": "python", "Базы данных": "sql", "общение": "communication"} {
		got, ok := c.NormalizeSkill(in)
		if !ok || got != want {
			t.Errorf("NormalizeSkill(%q) = %q,%v; want %q", in, got, ok, want)
		}
	}
	if _, ok := c.NormalizeSkill("квантовая физика"); ok {
		t.Error("unknown skill must not normalize")
	}
}

func TestCatalogFiltersInactiveAndPast(t *testing.T) {
	c := testCatalog()
	if c.Course("c4") != nil {
		t.Error("inactive course must be excluded")
	}
	if c.Event("e2") != nil {
		t.Error("past event must be excluded")
	}
}

func TestRankRolesPrefersInterests(t *testing.T) {
	c := testCatalog()
	p := &domain.StudentProfile{Interests: []string{"анализ данных", "математика"}, Values: []string{"удалённая работа"}}
	skills := map[string]float64{"sql": 2}
	ranked := RankRoles(c, p, skills)
	if ranked[0].RoleID != "r1" {
		t.Fatalf("expected data analyst first, got %s (%v)", ranked[0].Title, ranked[0].Score)
	}
	if len(ranked[0].Gaps) != 2 {
		t.Fatalf("expected 2 gaps, got %+v", ranked[0].Gaps)
	}
	// самый большой взвешенный разрыв — первым
	if ranked[0].Gaps[0].Skill != "sql" && ranked[0].Gaps[0].Skill != "python" {
		t.Fatalf("unexpected gap order %+v", ranked[0].Gaps)
	}
}

func TestDislikedRoleIsPenalisedAndExcluded(t *testing.T) {
	c := testCatalog()
	p := &domain.StudentProfile{Interests: []string{"анализ данных"}, DislikedRole: []string{"r1"}}
	ranked := RankRoles(c, p, map[string]float64{})
	if ranked[0].RoleID == "r1" {
		t.Fatal("disliked role must not be first")
	}
	for _, pk := range SelectDiverse(ranked, 3, p.DislikedRole) {
		if pk.RoleID == "r1" {
			t.Fatal("disliked role must be excluded from picks")
		}
	}
}

func TestSelectDiverseKindsAndAreas(t *testing.T) {
	c := testCatalog()
	p := &domain.StudentProfile{Interests: []string{"анализ данных"}}
	picks := SelectDiverse(RankRoles(c, p, map[string]float64{}), 3, nil)
	if len(picks) != 3 {
		t.Fatalf("want 3 picks, got %d", len(picks))
	}
	if picks[0].Kind != domain.TrajectoryNearest || picks[1].Kind != domain.TrajectoryGrowth {
		t.Fatalf("unexpected kinds: %v %v", picks[0].Kind, picks[1].Kind)
	}
	seen := map[string]bool{}
	for _, pk := range picks {
		if seen[pk.RoleID] {
			t.Fatal("duplicate role in picks")
		}
		seen[pk.RoleID] = true
	}
}

func TestPickCoursesCoversGaps(t *testing.T) {
	c := testCatalog()
	gaps := []domain.SkillGap{{Skill: "sql", Current: 1, Required: 3, Weight: 1}, {Skill: "python", Current: 0, Required: 2, Weight: 0.7}}
	recs := PickCourses(c, gaps, "online", 5)
	if len(recs) != 2 {
		t.Fatalf("want 2 courses, got %+v", recs)
	}
	for _, r := range recs {
		if r.ID == "c3" || r.ID == "c4" {
			t.Fatalf("irrelevant/inactive course picked: %s", r.ID)
		}
	}
}

func TestRuleBasedPlanUsesOnlyCatalog(t *testing.T) {
	c := testCatalog()
	p := &domain.StudentProfile{Interests: []string{"анализ данных"}, WeeklyHours: 5}
	cands := BuildCandidates(c, p, map[string]float64{}, 2, nil)
	if len(cands) != 2 {
		t.Fatalf("want 2 candidates, got %d", len(cands))
	}
	plan := RuleBasedPlan(c, cands[0], p)
	if len(plan.Steps) < 3 {
		t.Fatalf("plan too short: %+v", plan.Steps)
	}
	for _, st := range plan.Steps {
		switch st.Kind {
		case domain.StepCourse:
			if c.Course(st.RefID) == nil {
				t.Errorf("course step references unknown id %s", st.RefID)
			}
		case domain.StepEvent:
			if c.Event(st.RefID) == nil {
				t.Errorf("event step references unknown id %s", st.RefID)
			}
		case domain.StepVacancy:
			if c.Vacancy(st.RefID) == nil {
				t.Errorf("vacancy step references unknown id %s", st.RefID)
			}
		}
		if st.WeekTo < st.WeekFrom {
			t.Errorf("bad weeks %d..%d", st.WeekFrom, st.WeekTo)
		}
	}
}

func TestWeeksFor(t *testing.T) {
	if WeeksFor(24, 6) != 4 || WeeksFor(1, 10) != 1 || WeeksFor(13, 0) != 3 {
		t.Fatal("WeeksFor mismatch")
	}
}

func TestSemanticAffinityLiftsRoleWithoutKeywordMatch(t *testing.T) {
	c := testCatalog()
	p := &domain.StudentProfile{}
	base := RankRoles(c, p, map[string]float64{})
	last := base[len(base)-1].RoleID
	sem := map[string]float64{last: 1}
	ranked := RankRolesWith(c, p, map[string]float64{}, sem)
	if ranked[0].RoleID != last {
		t.Fatalf("semantic affinity should lift %s to the top, got %s", last, ranked[0].RoleID)
	}
	if ranked[0].Breakdown["semantic"] != 1 {
		t.Fatalf("breakdown must expose semantic component: %+v", ranked[0].Breakdown)
	}
}

func TestFindSkillsWordForms(t *testing.T) {
	c := NewCatalog([]domain.Skill{
		{ID: "statistics", Name: "Статистика", Aliases: []string{"статистика"}},
		{ID: "copywriting", Name: "Копирайтинг", Aliases: []string{"тексты"}},
		{ID: "finance", Name: "Финансы", Aliases: []string{"финансы"}},
	}, nil, nil, nil, nil)
	if got := c.FindSkillsInText("нужно знание статистики"); len(got) != 1 || got[0] != "statistics" {
		t.Errorf("word form not found: %v", got)
	}
	// короткие основы не ищем: «текст объявления» — не копирайтинг, «финансовый аналитик» — не навык «Финансы»
	if got := c.FindSkillsInText("проверить текст объявления, хочу стать финансовым аналитиком"); len(got) != 0 {
		t.Errorf("false positives: %v", got)
	}
}
