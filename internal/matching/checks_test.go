package matching

import (
	"strings"
	"testing"

	"github.com/pulse/career-assistant/internal/domain"
)

func TestAddChecks(t *testing.T) {
	skills := []domain.Skill{{ID: "sql", Name: "SQL"}, {ID: "english", Name: "Английский"}, {ID: "excel", Name: "Excel"}}
	role := domain.JobRole{ID: "r1", Title: "Аналитик", Area: "data", Skills: []domain.RequiredSkill{{Skill: "sql", Level: 3, Weight: 1}, {Skill: "english", Level: 3, Weight: 0.6}}}
	courses := []domain.Course{{ID: "c1", Title: "SQL", IsActive: true, Skills: []domain.CourseSkill{{Skill: "sql", Gain: 1}}}}
	cat := NewCatalog(skills, []domain.JobRole{role}, courses, nil, nil)
	c := Candidate{Pick: Pick{RoleMatch: RoleMatch{Role: cat.Role("r1"), Gaps: []domain.SkillGap{
		{Skill: "sql", Required: 3, Weight: 1}, {Skill: "english", Required: 3, Weight: 0.6}}}}}
	p := &domain.StudentProfile{Completeness: 0.2, Missing: []string{"интересы", "навыки"}}
	tr := domain.Trajectory{Steps: []domain.TrajectoryStep{{Kind: domain.StepCourse, RefID: "c1", Skills: []string{"sql"}, WeekFrom: 1}}}

	AddChecks(cat, c, p, &tr, func(s string) bool { return s == "sql" })
	AddChecks(cat, c, p, &tr, func(s string) bool { return s == "sql" }) // идемпотентно

	refs := map[string]int{}
	for _, st := range tr.Steps {
		refs[st.RefID]++
	}
	if refs["ability:numeric"] != 1 || refs["ability:logic"] != 1 || refs["skillcheck:sql"] != 1 || len(tr.Steps) != 4 {
		t.Fatalf("steps %+v", tr.Steps)
	}
	kinds := map[string]domain.Uncertainty{}
	for _, u := range tr.Uncertainty {
		kinds[u.Kind+":"+u.Skill] = u
	}
	if _, ok := kinds["no_catalog_material:english"]; !ok {
		t.Fatalf("english has no material: %+v", tr.Uncertainty)
	}
	if _, ok := kinds["no_catalog_material:sql"]; ok {
		t.Fatal("sql is covered by a step")
	}
	if _, ok := kinds["no_events:"]; !ok {
		t.Fatal("no events must be marked")
	}
	if u, ok := kinds["low_profile_data:"]; !ok || !strings.Contains(u.Text, "20%") {
		t.Fatalf("low profile: %+v", tr.Uncertainty)
	}
	if len(tr.Uncertainty) != 5 { // 2 теста + английский + мероприятия + профиль
		t.Fatalf("uncertainty duplicated: %d %+v", len(tr.Uncertainty), tr.Uncertainty)
	}
	// с результатами тестов шагов-тестов способностей нет
	p.Abilities = map[string]domain.AbilityScore{"numeric": {}, "logic": {}}
	tr2 := domain.Trajectory{}
	AddChecks(cat, c, p, &tr2, nil)
	for _, st := range tr2.Steps {
		if strings.HasPrefix(st.RefID, "ability:") {
			t.Fatal("ability test step despite results")
		}
	}
}
