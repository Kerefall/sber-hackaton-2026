package main

import (
	"testing"
)

func TestSplitProfiles(t *testing.T) {
	paras := []string{
		"1: Стажер Java",
		"Образование: Высшее (Computer Science).",
		"Опыт работы: Не требуется. Преимуществом будет пет-проект.",
		"Знания и навыки: Hard: уверенное знание Java Core; базовое знание Spring; SQL на уровне запросов. Soft: внимательность к деталям, умение работать в команде.",
		"Знание языков: Английский — B1/B2 (чтение документации).",
		"Должностные обязанности: Разработка модулей; написание unit-тестов.",
		"2: Стажер HR",
		"Знания и навыки:",
		"Hard: навыки скрининга резюме.",
		"Soft: эмпатия.",
	}
	ps := splitProfiles(paras)
	if len(ps) != 2 {
		t.Fatalf("profiles: %d", len(ps))
	}
	p := ps[0]
	if p.Title != "Стажер Java" || p.Hard == "" || p.Soft == "" || p.Languages == "" || p.Duties == "" {
		t.Fatalf("fields: %+v", p)
	}
	if p.Hard != "уверенное знание Java Core; базовое знание Spring; SQL на уровне запросов." {
		t.Fatalf("hard must stop at Soft: %q", p.Hard)
	}
	if ps[1].Hard != "навыки скрининга резюме." || ps[1].Soft != "эмпатия." {
		t.Fatalf("labels on separate lines: %+v", ps[1])
	}
}

func TestHardSkillLevels(t *testing.T) {
	got := map[string]float64{}
	for _, r := range hardSkills("уверенное знание Java Core; базовое знание Spring; SQL на уровне запросов; понимание работы Linux") {
		got[r.Skill] = r.Level
	}
	if got["java"] != 3 || got["sql"] != 2 || got["linux"] != 1 {
		t.Fatalf("levels: %v", got)
	}
	// «Linux» не должен давать UX-исследования, «PowerPoint» — ERP/бухгалтерию
	for _, r := range hardSkills("администрирование Linux; Excel и PowerPoint") {
		if r.Skill == "ux_research" || r.Skill == "accounting" {
			t.Fatalf("false positive %s", r.Skill)
		}
	}
	// «глубокого обучения» — это ML, а не «глубокое знание»
	for _, r := range hardSkills("знание основ фреймворков глубокого обучения (PyTorch)") {
		if r.Skill == "ml" && r.Level != 1 {
			t.Fatalf("ml level %v", r.Level)
		}
	}
}

func TestEnglishSkill(t *testing.T) {
	cases := map[string]float64{"Английский — B1/B2 (чтение)": 2, "Английский — B2 (Upper-Intermediate) и выше": 3, "Английский — не ниже B2/C1": 3}
	for in, want := range cases {
		e := englishSkill(in)
		if e == nil || e.Level != want {
			t.Fatalf("%q → %+v, want %v", in, e, want)
		}
	}
	if englishSkill("не требуется") != nil {
		t.Fatal("no CEFR → no skill")
	}
}

func TestContentSkills(t *testing.T) {
	s := contentSkills("Визуализация в Python: matplotlib", "", "Как строить графики.")
	ids := map[string]bool{}
	for _, c := range s {
		ids[c.Skill] = true
	}
	if !ids["python"] || !ids["data_viz"] {
		t.Fatalf("skills: %+v", s)
	}
	// мягкий навык только из описания не засчитывается
	if got := contentSkills("Здоровый сон", "", "Помогает справляться со стрессом и стрессом"); len(got) != 0 {
		t.Fatalf("soft from description: %+v", got)
	}
}

func TestRoleMetaVocabulary(t *testing.T) {
	seen := map[string]bool{}
	for _, m := range roleMeta {
		if seen[m.Slug] {
			t.Fatalf("duplicate slug %s", m.Slug)
		}
		seen[m.Slug] = true
		if m.Block == "" || m.Area == "" || len(m.Tags) == 0 || len(m.Values) == 0 {
			t.Fatalf("incomplete meta %+v", m)
		}
	}
}
