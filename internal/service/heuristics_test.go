package service

import (
	"testing"

	"github.com/pulse/career-assistant/internal/domain"
	"github.com/pulse/career-assistant/internal/matching"
)

func cat() *matching.Catalog {
	return matching.NewCatalog(
		[]domain.Skill{
			{ID: "python", Name: "Python", Aliases: []string{"питон"}},
			{ID: "excel", Name: "Excel и таблицы", Aliases: []string{"excel", "эксель"}},
		},
		[]domain.JobRole{{ID: "r-da", Title: "Аналитик данных"}, {ID: "r-sales", Title: "Менеджер по продажам"}},
		nil, nil, nil)
}

func has(xs []string, x string) bool {
	for _, v := range xs {
		if v == x {
			return true
		}
	}
	return false
}

func TestHeuristicPositiveIsNotNegative(t *testing.T) {
	// «мНЕ НРАВится» не должно восприниматься как отрицание
	ex := HeuristicExtract(cat(), "Мне нравится разбираться в цифрах, немного пишу на Python")
	if !has(ex.Interests, "анализ данных") {
		t.Fatalf("interest not extracted: %+v", ex.Interests)
	}
	if len(ex.Skills) != 1 || ex.Skills[0].Skill != "python" || ex.Skills[0].Level != 1 {
		t.Fatalf("skill not extracted: %+v", ex.Skills)
	}
}

func TestHeuristicClauseLevelNegation(t *testing.T) {
	ex := HeuristicExtract(cat(), "Аналитик данных звучит интересно! А вот менеджер по продажам мне не нравится")
	if !has(ex.LikedRoles, "r-da") {
		t.Fatalf("liked role missing: %+v", ex)
	}
	if has(ex.DislikedRoles, "r-da") || !has(ex.DislikedRoles, "r-sales") {
		t.Fatalf("wrong disliked roles: %+v", ex.DislikedRoles)
	}
}

func TestHeuristicHoursFormatValues(t *testing.T) {
	ex := HeuristicExtract(cat(), "Важна удалённая работа и карьерный рост. Готов уделять 8 часов в неделю, лучше онлайн. Я на 3 курсе")
	if ex.WeeklyHours != 8 || ex.PreferFormat != "online" || ex.CourseYear != 3 {
		t.Fatalf("hours/format/year: %+v", ex)
	}
	if !has(ex.Values, "удалённая работа") || !has(ex.Values, "карьерный рост") {
		t.Fatalf("values: %+v", ex.Values)
	}
}

func TestDetectSafety(t *testing.T) {
	cases := map[string]string{
		"Хочу стать дизайнером":            "none",
		"Я совсем выгорел и не справляюсь": "distress",
		"иногда думаю, что не хочу жить":   "crisis",
	}
	for in, want := range cases {
		if got := DetectSafety(in); got != want {
			t.Errorf("DetectSafety(%q) = %s, want %s", in, got, want)
		}
	}
}

func TestCompletenessAndMerge(t *testing.T) {
	p := &domain.StudentProfile{}
	ComputeCompleteness(p, false)
	if p.Completeness != 0 || len(p.Missing) == 0 {
		t.Fatalf("empty profile: %+v", p)
	}
	changes := MergeExtraction(p, Extraction{
		Interests: []string{"дизайн", "дизайн", "тексты"}, Values: []string{"творчество"},
		Skills: []domain.SkillLevel{{Skill: "figma", Level: 2}}, LikedRoles: []string{"r1"}, WeeklyHours: 5,
	})
	if len(p.Interests) != 2 || len(changes) == 0 {
		t.Fatalf("merge failed: %+v / %v", p, changes)
	}
	// повторное «нравится → не нравится» переносит роль
	MergeExtraction(p, Extraction{DislikedRoles: []string{"r1"}})
	if len(p.LikedRoles) != 0 || len(p.DislikedRole) != 1 {
		t.Fatalf("role move failed: %+v", p)
	}
	ComputeCompleteness(p, true)
	if p.Completeness <= 0.3 {
		t.Fatalf("completeness too low: %v", p.Completeness)
	}
}

func TestRoleMentionedDisambiguates(t *testing.T) {
	c := matching.NewCatalog(nil, []domain.JobRole{
		{ID: "da", Title: "Аналитик данных"}, {ID: "fa", Title: "Финансовый аналитик"},
		{ID: "hr", Title: "HR-специалист / рекрутер"}, {ID: "ml", Title: "ML-инженер (junior)"},
	}, nil, nil, nil)
	ex := HeuristicExtract(c, "Хочу стать аналитиком данных или рекрутером")
	if !has(ex.LikedRoles, "da") || !has(ex.LikedRoles, "hr") || has(ex.LikedRoles, "fa") {
		t.Fatalf("liked roles: %+v", ex.LikedRoles)
	}
	ex = HeuristicExtract(c, "Мне интересна профессия ML-инженера")
	if !has(ex.LikedRoles, "ml") {
		t.Fatalf("ml not matched: %+v", ex.LikedRoles)
	}
	ex = HeuristicExtract(c, "Немного пишу на Python")
	if has(ex.Interests, "тексты") {
		t.Fatalf("false interest: %+v", ex.Interests)
	}
}
