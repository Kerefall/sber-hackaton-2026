package service

import (
	"strings"
	"testing"
	"time"

	"github.com/pulse/career-assistant/internal/domain"
	"github.com/pulse/career-assistant/internal/matching"
)

func compareCatalog() *matching.Catalog {
	skills := []domain.Skill{
		{ID: "sql", Name: "SQL", Category: "hard"},
		{ID: "python", Name: "Python", Category: "hard"},
		{ID: "bpmn", Name: "Моделирование процессов", Category: "hard"},
		{ID: "comm", Name: "Коммуникация", Category: "soft"},
	}
	roles := []domain.JobRole{
		{ID: "r-da", Title: "Аналитик данных", Area: "data", Tags: []string{"анализ данных"}, SalaryFrom: 70000, SalaryTo: 120000,
			Skills: []domain.RequiredSkill{{Skill: "sql", Level: 3, Weight: 1}, {Skill: "python", Level: 2, Weight: 0.8}, {Skill: "comm", Level: 2, Weight: 0.5}}},
		{ID: "r-ba", Title: "Бизнес-аналитик", Area: "business", SalaryFrom: 65000, SalaryTo: 110000,
			Skills: []domain.RequiredSkill{{Skill: "sql", Level: 2, Weight: 0.7}, {Skill: "bpmn", Level: 3, Weight: 1}, {Skill: "comm", Level: 3, Weight: 0.8}}},
		{ID: "r-qa", Title: "Тестировщик (QA-инженер)", Area: "it", SalaryFrom: 50000, SalaryTo: 100000,
			Skills: []domain.RequiredSkill{{Skill: "sql", Level: 1, Weight: 0.5}}},
	}
	courses := []domain.Course{
		{ID: "c-sql", Title: "SQL с нуля", DurationHours: 12, IsActive: true, Skills: []domain.CourseSkill{{Skill: "sql", Gain: 2}}},
		{ID: "c-py", Title: "Python для анализа", DurationHours: 24, IsActive: true, Skills: []domain.CourseSkill{{Skill: "python", Gain: 2}}},
		{ID: "c-bpmn", Title: "BPMN на практике", DurationHours: 18, IsActive: true, Skills: []domain.CourseSkill{{Skill: "bpmn", Gain: 2}}},
	}
	events := []domain.Event{{ID: "e1", Title: "Встреча с аналитиком", RoleIDs: []string{"r-da"}, StartsAt: time.Now().Add(72 * time.Hour)}}
	vacancies := []domain.Vacancy{
		{ID: "v1", Title: "Стажёр-аналитик", Company: "Банк", RoleID: "r-da", IsActive: true},
		{ID: "v2", Title: "Junior-аналитик", Company: "Ритейл", RoleID: "r-da", IsActive: true},
		{ID: "v3", Title: "Стажёр BA", Company: "Телеком", RoleID: "r-ba", IsActive: true},
	}
	return matching.NewCatalog(skills, roles, courses, events, vacancies)
}

func TestCompareRequest(t *testing.T) {
	c := compareCatalog()
	cases := []struct {
		text string
		ok   bool
		ids  []string
	}{
		{"Сравни аналитика данных и бизнес-аналитика", true, []string{"r-da", "r-ba"}},
		{"что лучше: тестировщиком или аналитиком данных?", true, []string{"r-da", "r-qa"}},
		{"Сравни подходящие мне роли", true, nil},
		{"чем отличается аналитик данных?", true, []string{"r-da"}},
		{"Мне нравится аналитик данных", false, nil},
		{"аналитик данных или бизнес-аналитик", false, nil}, // нет просьбы сравнить или выбрать
		{"не надо сравнивать, просто собери траектории", false, nil},
	}
	for _, tc := range cases {
		ids, ok := compareRequest(c, tc.text)
		if ok != tc.ok {
			t.Errorf("%q: ok=%v, want %v", tc.text, ok, tc.ok)
			continue
		}
		if strings.Join(ids, ",") != strings.Join(tc.ids, ",") {
			t.Errorf("%q: ids=%v, want %v", tc.text, ids, tc.ids)
		}
	}
}

func TestBuildComparison(t *testing.T) {
	c := compareCatalog()
	p := &domain.StudentProfile{WeeklyHours: 6, Interests: []string{"анализ данных"}, Completeness: 0.6}
	skills := map[string]float64{"sql": 1, "comm": 3}
	ranked := matching.RankRoles(c, p, skills)

	ids, err := resolveCompareIDs(c, ranked, p, []string{"r-da", "r-ba"})
	if err != nil {
		t.Fatal(err)
	}
	cmp := buildComparison(c, p, skills, ranked, ids)
	if len(cmp.Roles) != 2 || cmp.Roles[0].RoleID != "r-da" {
		t.Fatalf("roles: %+v", cmp.Roles)
	}
	da := cmp.Roles[0]
	// SQL 1 из 3 (вес 1), Python 0 из 2 (0.8), коммуникация закрыта (0.5) → (0.333+0+0.5)/2.3 ≈ 0.36
	if da.Readiness < 0.35 || da.Readiness > 0.37 {
		t.Errorf("readiness: %v", da.Readiness)
	}
	// разрывы SQL и Python закрываются курсами 12+24 ч → 6 недель при 6 ч/нед
	if da.CourseHours != 36 || da.WeeksToReady != 6 {
		t.Errorf("course plan: %d h, %d weeks, courses %+v", da.CourseHours, da.WeeksToReady, da.Courses)
	}
	if da.Vacancies != 2 || len(da.Events) != 1 {
		t.Errorf("market: vacancies %d, events %d", da.Vacancies, len(da.Events))
	}
	// SQL нужен обеим ролям и у обеих это разрыв — общий фундамент
	if len(cmp.SharedGaps) != 1 || cmp.SharedGaps[0] != "SQL" || len(cmp.SharedCourse) != 1 || cmp.SharedCourse[0].ID != "c-sql" {
		t.Errorf("shared: %v %+v", cmp.SharedGaps, cmp.SharedCourse)
	}
	if cmp.Skills[0].Skill != "sql" || cmp.Skills[0].SharedBy != 2 || cmp.Skills[0].Required["r-ba"] != 2 {
		t.Errorf("matrix: first row %+v", cmp.Skills[0])
	}
	aspects := map[string]string{}
	for _, h := range cmp.Highlights {
		aspects[h.Aspect] = h.RoleID
	}
	if aspects["fit"] != "r-da" || aspects["salary"] != "r-da" || aspects["demand"] != "r-da" {
		t.Errorf("highlights: %+v", cmp.Highlights)
	}
	text := ComparisonText(cmp)
	for _, want := range []string{"Аналитик данных — соответствие", "Бизнес-аналитик", "около 6 нед.", "70–120 тыс. ₽", "Общее для всех вариантов — SQL"} {
		if !strings.Contains(text, want) {
			t.Errorf("text has no %q:\n%s", want, text)
		}
	}
}

func TestResolveCompareIDs(t *testing.T) {
	c := compareCatalog()
	p := &domain.StudentProfile{}
	ranked := matching.RankRoles(c, p, map[string]float64{})
	if _, err := resolveCompareIDs(c, ranked, p, []string{"r-da", "nope"}); err == nil {
		t.Error("unknown role must fail")
	}
	if _, err := resolveCompareIDs(c, ranked, p, []string{"r-da", "r-ba", "r-qa", "r-da2"}); err == nil {
		t.Error("unknown 4th role must fail")
	}
	ids, err := resolveCompareIDs(c, ranked, p, []string{"r-qa"})
	if err != nil || len(ids) != 2 || ids[0] != "r-qa" {
		t.Errorf("single role must be completed with the best other: %v %v", ids, err)
	}
	ids, err = resolveCompareIDs(c, ranked, p, nil)
	if err != nil || len(ids) < 2 {
		t.Errorf("default must pick top roles: %v %v", ids, err)
	}
}
