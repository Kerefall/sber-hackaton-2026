package service

import (
	"strings"
	"testing"

	"github.com/pulse/career-assistant/internal/domain"
	"github.com/pulse/career-assistant/internal/storage"
)

func TestSkillCheckRequest(t *testing.T) {
	c := compareCatalog()
	cases := []struct {
		text  string
		skill string
		ok    bool
	}{
		{"Проверь мой SQL", "sql", true},
		{"хочу подтвердить навык python", "python", true},
		{"дай задачи по SQL", "sql", true},
		{"Давай тест по Python", "python", true},
		{"Хочу подтвердить свои навыки", "", true},
		{"проверь мой уровень", "", true},
		{"Проверь, как я знаю SQL", "sql", true},
		{"проверь мои знания", "", true},
		{"давай тест", "", false},                       // это мини-тест soft skills
		{"хочу подтвердить soft skills", "", false},     // тоже
		{"не надо проверять мой sql", "", false},        // отказ
		{"Я знаю SQL и немного Python", "", false},      // рассказ о себе, а не просьба
		{"какие задачи у аналитика данных?", "", false}, // вопрос о профессии
	}
	for _, tc := range cases {
		skill, ok := skillCheckRequest(c, tc.text)
		if ok != tc.ok || skill != tc.skill {
			t.Errorf("%q: (%q, %v), ожидали (%q, %v)", tc.text, skill, ok, tc.skill, tc.ok)
		}
	}
}

func TestSkillCheckListOrder(t *testing.T) {
	c := compareCatalog()
	p := &domain.StudentProfile{Skills: []domain.SkillLevel{
		{Skill: "sql", Level: 3, Source: "resume"},
		{Skill: "python", Level: 2, Source: VerifiedSource},
	}}
	skills := map[string]float64{"sql": 3, "python": 2}
	list := skillCheckList(c, p, skills, map[string]storage.SkillCheckStat{"sql": {AttemptsDay: 2}})
	if len(list) != 2 { // в тестовом справочнике только sql и python из банка задач
		t.Fatalf("список %+v", list)
	}
	if list[0].Skill != "sql" || list[0].Verified || list[0].AttemptsLeft != 1 || list[0].Reason == "" {
		t.Fatalf("первым должен идти неподтверждённый SQL: %+v", list[0])
	}
	if !list[1].Verified {
		t.Fatalf("Python подтверждён: %+v", list[1])
	}
	offers := skillCheckOffers(list, "")
	if len(offers) != 1 || offers[0].Skill != "sql" {
		t.Fatalf("предлагать стоит неподтверждённые: %+v", offers)
	}
	if !strings.Contains(skillCheckOfferText(offers), "SQL") {
		t.Fatal(skillCheckOfferText(offers))
	}
}

func TestApplyVerified(t *testing.T) {
	p := &domain.StudentProfile{Skills: []domain.SkillLevel{{Skill: "sql", Level: 3, Source: "resume"}}}
	r := &SkillCheckResult{Name: "SQL"}
	ch := applyVerified(p, "sql", 2, r)
	if p.Skills[0].Level != 2 || p.Skills[0].Source != VerifiedSource || r.Before != 3 || r.BeforeSource != "resume" || len(ch) != 1 {
		t.Fatalf("уровень со слов должен замениться подтверждённым: %+v %+v %v", p.Skills, r, ch)
	}
	if ch := applyVerified(p, "python", 0, &SkillCheckResult{Name: "Python"}); len(ch) != 0 || len(p.Skills) != 1 {
		t.Fatal("нулевой результат по новому навыку не добавляет его в профиль")
	}
	applyVerified(p, "python", 3, &SkillCheckResult{Name: "Python"})
	if len(p.Skills) != 2 || p.Skills[1].Level != 3 {
		t.Fatalf("новый навык: %+v", p.Skills)
	}
	r.Level, r.LevelLabel, r.Correct, r.Total, r.WeakTopics = 2, "базовый", 2, 6, []string{"GROUP BY и HAVING"}
	r.Courses = skillCourses(compareCatalog(), "sql", 2, 2)
	s := skillCheckSummary(r)
	if !strings.Contains(s, "со слов") || !strings.Contains(s, "GROUP BY") || !strings.Contains(s, "SQL с нуля") {
		t.Fatalf("итог: %s", s)
	}
}

// Подтверждённый уровень не перезаписывается словами: ни диалогом, ни резюме, ни ручной правкой метки.
func TestVerifiedLevelIsProtected(t *testing.T) {
	p := &domain.StudentProfile{Skills: []domain.SkillLevel{{Skill: "python", Level: 2, Source: VerifiedSource}}}
	MergeExtraction(p, Extraction{Skills: []domain.SkillLevel{{Skill: "python", Level: 4}}})
	if p.Skills[0].Level != 2 {
		t.Fatalf("диалог поднял подтверждённый уровень: %+v", p.Skills)
	}
	imp := planResumeImport(cat(), p, map[string]float64{"python": 2}, ParsedResume{Skills: []ParsedResumeSkill{{Skill: "python", Level: 3}}})
	if imp.Skills[0].Action != "keep" {
		t.Fatalf("резюме не должно менять подтверждённый уровень: %+v", imp.Skills[0])
	}
	same := []domain.SkillLevel{{Skill: "python", Level: 2}}
	if err := applyPatch(cat(), p, ProfilePatch{Skills: &same}); err != nil || p.Skills[0].Source != VerifiedSource {
		t.Fatalf("тот же уровень — метка сохраняется: %+v %v", p.Skills, err)
	}
	up := []domain.SkillLevel{{Skill: "python", Level: 4, Source: VerifiedSource}}
	if err := applyPatch(cat(), p, ProfilePatch{Skills: &up}); err != nil || p.Skills[0].Source != "self" {
		t.Fatalf("метку «подтверждён» нельзя выставить вручную: %+v %v", p.Skills, err)
	}
}
