package service

import (
	"context"
	"io"
	"log/slog"
	"strings"
	"testing"

	"github.com/pulse/career-assistant/internal/domain"
	"github.com/pulse/career-assistant/internal/matching"
)

func vacancyCatalog() *matching.Catalog {
	skills := []domain.Skill{
		{ID: "sql", Name: "SQL", Category: "hard", Aliases: []string{"sql", "postgresql", "базы данных"}},
		{ID: "python", Name: "Python", Category: "hard", Aliases: []string{"python", "питон"}},
		{ID: "excel", Name: "Excel и таблицы", Category: "hard", Aliases: []string{"excel", "эксель"}},
		{ID: "statistics", Name: "Статистика", Category: "hard", Aliases: []string{"статистика", "матстат"}},
		{ID: "data_viz", Name: "Визуализация данных", Category: "hard", Aliases: []string{"tableau", "power bi", "дашборды"}},
		{ID: "english", Name: "Английский язык", Category: "hard", Aliases: []string{"английский", "english"}},
		{ID: "communication", Name: "Коммуникация", Category: "soft", Aliases: []string{"коммуникабельность", "коммуникативные навыки"}},
	}
	roles := []domain.JobRole{
		{ID: "r-da", Title: "Аналитик данных", Skills: []domain.RequiredSkill{{Skill: "sql", Level: 3, Weight: 1}, {Skill: "python", Level: 2, Weight: 0.8}, {Skill: "statistics", Level: 2, Weight: 0.6}}},
		{ID: "r-smm", Title: "SMM-специалист", Skills: []domain.RequiredSkill{{Skill: "communication", Level: 3, Weight: 1}}},
	}
	courses := []domain.Course{
		{ID: "c-sql", Title: "SQL с нуля", DurationHours: 12, IsActive: true, Skills: []domain.CourseSkill{{Skill: "sql", Gain: 2}}},
		{ID: "c-py", Title: "Python для анализа", DurationHours: 24, IsActive: true, Skills: []domain.CourseSkill{{Skill: "python", Gain: 2}}},
	}
	vacancies := []domain.Vacancy{
		{ID: "v1", Title: "Стажёр-аналитик", Company: "Банк", RoleID: "r-da", IsActive: true,
			Skills: []domain.RequiredSkill{{Skill: "sql", Level: 2, Weight: 1}, {Skill: "excel", Level: 2, Weight: 0.6}}},
		{ID: "v2", Title: "SMM-стажёр", Company: "Агентство", RoleID: "r-smm", IsActive: true,
			Skills: []domain.RequiredSkill{{Skill: "communication", Level: 2, Weight: 1}}},
	}
	return matching.NewCatalog(skills, roles, courses, nil, vacancies)
}

const sampleVacancy = `Junior аналитик данных
ООО «Ромашка Тех»

Чем предстоит заниматься:
• Строить дашборды в Tableau для команды продаж
• Готовить выгрузки и отчёты

Требования:
• Уверенное знание SQL (PostgreSQL)
• Python на базовом уровне
• Опыт работы от 1 года
• Знание статистики
• Высшее образование (техническое или экономическое)

Будет плюсом:
• Английский язык
• Опыт с Airflow и ClickHouse

Мы предлагаем:
• Зарплата от 90 000 до 120 000 ₽
• Гибридный формат, офис в центре
• Обучение Python за счёт компании, коммуникабельная команда`

func TestParseVacancy(t *testing.T) {
	v := ParseVacancy(vacancyCatalog(), sampleVacancy)
	if v.Title != "Junior аналитик данных" || v.Level != "junior" || v.Experience != 1 || v.Format != "hybrid" {
		t.Errorf("header: title=%q level=%q exp=%d format=%q", v.Title, v.Level, v.Experience, v.Format)
	}
	if v.SalaryFrom != 90000 || v.SalaryTo != 120000 {
		t.Errorf("salary: %d–%d", v.SalaryFrom, v.SalaryTo)
	}
	got := map[string]ParsedRequirement{}
	for _, r := range v.Requirements {
		got[r.Skill] = r
	}
	// junior с опытом от года → база 3; «уверенное» +0.5; «базовом» −1
	check := map[string]struct {
		section string
		level   float64
	}{
		"sql": {sectionRequired, 3.5}, "python": {sectionRequired, 2}, "statistics": {sectionRequired, 3},
		"data_viz": {sectionDuties, 3}, "english": {sectionNice, 3},
	}
	for id, want := range check {
		r, ok := got[id]
		if !ok {
			t.Errorf("%s not found", id)
			continue
		}
		if r.Section != want.section || r.Level != want.level {
			t.Errorf("%s: section=%s level=%v, want %s %v", id, r.Section, r.Level, want.section, want.level)
		}
	}
	// «коммуникабельная команда» и «обучение Python» — из раздела условий, это не требования
	if _, ok := got["communication"]; ok {
		t.Error("offer section must not produce requirements")
	}
	if strings.Join(v.Unknown, ",") != "Airflow,ClickHouse" {
		t.Errorf("unknown terms: %v", v.Unknown)
	}
	if len(v.Other) != 1 || !strings.Contains(v.Other[0], "образование") {
		t.Errorf("other: %v", v.Other)
	}
}

func TestParseSalaryAndLevel(t *testing.T) {
	cases := []struct {
		text     string
		from, to int
	}{
		{"зарплата 80 000 – 100 000 руб.", 80000, 100000},
		{"до 150 000 ₽ на руки", 0, 150000},
		{"от 60 тыс. руб", 60000, 0},
		{"офис на 5 этаже, 3 года на рынке", 0, 0},
		// найдено фаззингом: вилка, вырезанная из середины длинного числа, и перевёрнутые границы
		{"0000000100 000 до0100000", 0, 0},
		{"до 50 000 руб, а после испытательного срока от 80 000 руб", 80000, 0},
		{"120 000 - 90 000 руб", 90000, 0}, // перевёрнутая вилка отброшена, осталось число с валютой
	}
	for _, c := range cases {
		if f, to := parseSalary(c.text); f != c.from || to != c.to {
			t.Errorf("%q: %d–%d, want %d–%d", c.text, f, to, c.from, c.to)
		}
	}
	if vacancyLevel("Стажёр в отдел аналитики") != "internship" || vacancyLevel("Senior Python Developer") != "senior" {
		t.Error("level detection")
	}
}

func TestLooksLikeVacancy(t *testing.T) {
	if !looksLikeVacancy(sampleVacancy) {
		t.Error("sample vacancy not detected")
	}
	if !looksLikeVacancy("Разбери вакансию: нужен стажёр-аналитик, SQL и Excel, умение работать с данными, внимательность к деталям, обучаемость и желание расти в аналитике") {
		t.Error("explicit request not detected")
	}
	for _, s := range []string{
		"Привет, я учусь на экономиста и хочу понять, какие требования к аналитикам",
		"Расскажи, какие обязанности у тестировщика и какие условия работы обычно",
	} {
		if looksLikeVacancy(s) {
			t.Errorf("false positive: %q", s)
		}
	}
}

func TestBuildVacancyAnalysis(t *testing.T) {
	c := vacancyCatalog()
	s := &Service{log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	p := &domain.StudentProfile{WeeklyHours: 6}
	skills := map[string]float64{"sql": 2, "statistics": 3, "english": 3}
	pv := ParseVacancy(c, sampleVacancy)
	a := s.buildVacancyAnalysis(context.Background(), c, p, skills, pv, "")

	status := map[string]string{}
	for _, r := range a.Requirements {
		status[r.Skill] = r.Status
	}
	if status["sql"] != "partial" || status["python"] != "missing" || status["statistics"] != "have" || status["english"] != "have" {
		t.Errorf("statuses: %v", status)
	}
	// «будет плюсом» идёт в конце списка
	if a.Requirements[len(a.Requirements)-1].Section != sectionNice {
		t.Errorf("nice-to-have must be last: %+v", a.Requirements)
	}
	if a.Verdict != "grow" && a.Verdict != "almost" {
		t.Errorf("verdict: %s (match %v)", a.Verdict, a.Match)
	}
	if a.Role == nil || a.Role.RoleID != "r-da" {
		t.Errorf("role: %+v", a.Role)
	}
	if a.CourseHours != 36 || a.WeeksToReady != 6 {
		t.Errorf("plan: %d h, %d w, %+v", a.CourseHours, a.WeeksToReady, a.Courses)
	}
	if len(a.Similar) == 0 || a.Similar[0].ID != "v1" {
		t.Errorf("similar: %+v", a.Similar)
	}
	if !contains(a.Uncovered, "Визуализация данных") {
		t.Errorf("uncovered: %v", a.Uncovered)
	}
	text := VacancyText(a)
	for _, want := range []string{"Разобрал вакансию «Junior аналитик данных»", "Python", "«SQL с нуля» — 12 ч", "Стажёр-аналитик — Банк", "опыт от 1 года"} {
		if !strings.Contains(text, want) {
			t.Errorf("text has no %q:\n%s", want, text)
		}
	}
}

func TestMergeVacancy(t *testing.T) {
	pv := ParsedVacancy{Level: "junior", Requirements: []ParsedRequirement{{Skill: "sql", Level: 2, Section: sectionDuties}}}
	lp := &llmVacancyOut{Title: "Аналитик", Level: "middle"}
	lp.Required = append(lp.Required, struct {
		Skill string `json:"skill"`
		Level int    `json:"level"`
	}{"sql", 3}, struct {
		Skill string `json:"skill"`
		Level int    `json:"level"`
	}{"python", 2})
	lp.NiceToHave = []string{"english", "sql"}
	m := mergeVacancy(pv, lp)
	if m.Title != "Аналитик" || m.Level != "junior" {
		t.Errorf("header: %q %q (rules level must win)", m.Title, m.Level)
	}
	if len(m.Requirements) != 3 || m.Requirements[0].Section != sectionRequired || m.Requirements[0].Level != 3 {
		t.Errorf("merged: %+v", m.Requirements)
	}
	if m.Requirements[2].Skill != "english" || m.Requirements[2].Section != sectionNice {
		t.Errorf("nice: %+v", m.Requirements[2])
	}
}

func TestHeaderWordsAreNotSkills(t *testing.T) {
	c := matching.NewCatalog([]domain.Skill{{ID: "business_analysis", Name: "Бизнес-анализ", Aliases: []string{"требования", "bpmn"}}}, nil, nil, nil, nil)
	v := ParseVacancy(c, "Ищем повара в ресторан. Требования: опыт работы на кухне от двух лет, медкнижка. Условия: сменный график.")
	if len(v.Requirements) != 0 {
		t.Errorf("header word matched as skill: %+v", v.Requirements)
	}
	v = ParseVacancy(c, "Аналитик\nТребования:\n- сбор и описание требований, BPMN")
	if len(v.Requirements) != 1 {
		t.Errorf("real skill lost: %+v", v.Requirements)
	}
}

func TestVacancyTitleSkipsRequest(t *testing.T) {
	v := ParseVacancy(vacancyCatalog(), "Разбери вакансию, подхожу ли я?\n"+sampleVacancy)
	if v.Title != "Junior аналитик данных" {
		t.Errorf("title: %q", v.Title)
	}
}
