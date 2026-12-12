package service

import (
	"strings"
	"testing"

	"github.com/pulse/career-assistant/internal/domain"
	"github.com/pulse/career-assistant/internal/matching"
	"github.com/pulse/career-assistant/internal/softskills"
)

func TestWantsQuiz(t *testing.T) {
	yes := []string{"давай тест", "Давай пройдём мини-тест soft skills", "хочу пройти тест", "а можно тест на мягкие навыки?"}
	no := []string{"хочу стать тестировщиком", "не хочу тест", "люблю писать автотесты", "мне нравится анализировать данные"}
	for _, s := range yes {
		if !wantsQuiz(s) {
			t.Errorf("%q should start the quiz", s)
		}
	}
	for _, s := range no {
		if wantsQuiz(s) {
			t.Errorf("%q must not start the quiz", s)
		}
	}
}

func quizCatalog() *matching.Catalog {
	skills := []domain.Skill{
		{ID: softskills.Detail, Name: "Внимание к деталям", Category: domain.SkillSoft},
		{ID: softskills.Critical, Name: "Критическое мышление", Category: domain.SkillSoft},
		{ID: softskills.Presentation, Name: "Публичные выступления", Category: domain.SkillSoft},
	}
	courses := []domain.Course{
		{ID: "long", Title: "Риторика: полный курс", DurationHours: 40, IsActive: true, Skills: []domain.CourseSkill{{Skill: softskills.Presentation, Gain: 1}}},
		{ID: "short", Title: "Публичные выступления", DurationHours: 12, IsActive: true, Skills: []domain.CourseSkill{{Skill: softskills.Presentation, Gain: 1}}},
	}
	return matching.NewCatalog(skills, nil, courses, nil, nil)
}

func TestInterpretQuiz(t *testing.T) {
	v := interpretQuiz(quizCatalog(), []softskills.SkillScore{
		{Skill: softskills.Detail, Score: 85, Answered: 2}, {Skill: softskills.Critical, Score: 64, Answered: 3},
		{Skill: softskills.Presentation, Score: 31, Answered: 2},
	})
	if len(v.Strengths) != 2 || v.Strengths[0].Name != "Внимание к деталям" || v.Strengths[0].Level != 4.3 {
		t.Fatalf("strengths: %+v", v.Strengths)
	}
	if len(v.Growth) != 1 || v.Growth[0].Skill != softskills.Presentation || v.Growth[0].Tip == "" {
		t.Fatalf("growth: %+v", v.Growth)
	}
	if c := v.Growth[0].Courses; len(c) != 2 || c[0].ID != "short" {
		t.Fatalf("shortest catalog course first: %+v", c)
	}
	v.RolesBefore = []RoleRank{{RoleID: "a", Title: "A", Rank: 1}, {RoleID: "b", Title: "B", Rank: 2}}
	v.RolesAfter = []RoleRank{{RoleID: "b", Title: "B", Rank: 1, Score: 0.6}, {RoleID: "c", Title: "C", Rank: 2, Score: 0.5}}
	txt := quizResultText(v)
	for _, want := range []string{"Внимание к деталям — 85/100", "Публичные выступления", "«B» (60%) — поднялась", "«C» (50%) — новая в тройке", "не диагноз"} {
		if !strings.Contains(txt, want) {
			t.Errorf("result text misses %q:\n%s", want, txt)
		}
	}
}
