package service

import (
	"strings"
	"testing"

	"github.com/pulse/career-assistant/internal/domain"
)

const sampleResume = `Алина Демо
Екатеринбург · +7 (912) 345-67-89 · alina@example.com

О себе
Студентка 3 курса, хочу в аналитику данных.

Образование
Уральский федеральный университет, Институт радиоэлектроники и информационных технологий, 3 курс
Направление: Прикладная информатика

Опыт работы
Стажировка в «Ромашка Тех», июль–август 2026: готовила отчёты в Excel и выгрузки на SQL

Проекты
Дашборд продаж — анализ выгрузки магазина в Tableau, github.com/alina/sales
Телеграм-бот для расписания на Python

Навыки
SQL — уверенно, оконные функции
Python — базовый уровень, pandas
Английский язык B2
Docker, Airflow`

func TestParseResume(t *testing.T) {
	r := ParseResume(vacancyCatalog(), sampleResume)
	if r.University != "Уральский федеральный университет" || r.CourseYear != 3 || r.Specialty != "Прикладная информатика" || r.City != "" && r.City != "Екатеринбург" {
		t.Errorf("education: %q course=%d spec=%q city=%q", r.University, r.CourseYear, r.Specialty, r.City)
	}
	if !strings.HasPrefix(r.Faculty, "Институт радиоэлектроники") {
		t.Errorf("faculty: %q", r.Faculty)
	}
	lv := map[string]float64{}
	for _, s := range r.Skills {
		lv[s.Skill] = s.Level
	}
	// «уверенно» → 3, «базовый» → 1.5, B2 → 3; все уровни не выше 3
	if lv["sql"] != 3 || lv["python"] != 2 || lv["english"] != 3 || lv["excel"] != 2 || lv["data_viz"] != 2 {
		t.Errorf("levels: %v", lv)
	}
	if len(r.Experience) != 1 || !strings.Contains(r.Experience[0], "Ромашка") {
		t.Errorf("experience: %v", r.Experience)
	}
	if len(r.Projects) != 2 || r.Projects[0].Title != "Дашборд продаж" || r.Projects[0].URL != "https://github.com/alina/sales" {
		t.Errorf("projects: %+v", r.Projects)
	}
	if strings.Join(r.Unknown, ",") != "pandas,Docker,Airflow" {
		t.Errorf("unknown: %v (контакты и ссылки не должны попадать)", r.Unknown)
	}
	if !strings.Contains(r.About, "аналитику данных") {
		t.Errorf("about: %q", r.About)
	}
}

func TestLooksLikeResume(t *testing.T) {
	if !looksLikeResume(sampleResume) {
		t.Error("sample resume not detected")
	}
	if looksLikeResume(sampleVacancy) {
		t.Error("vacancy detected as resume")
	}
	if !looksLikeVacancy(sampleVacancy) {
		t.Error("vacancy lost")
	}
	if looksLikeResume("Я учусь на 3 курсе университета, знаю SQL и немного Python. Какие роли мне подходят?") {
		t.Error("short self-intro is not a resume")
	}
}

func TestPlanResumeImport(t *testing.T) {
	cat := vacancyCatalog()
	p := &domain.StudentProfile{City: "Казань", Experience: []string{"Стажировка в «Ромашка Тех», июль–август 2026: готовила отчёты в Excel и выгрузки на SQL"}}
	skills := map[string]float64{"sql": 4, "python": 1}
	r := planResumeImport(cat, p, skills, ParseResume(cat, sampleResume))
	act := map[string]string{}
	for _, s := range r.Skills {
		act[s.Skill] = s.Action
	}
	if act["sql"] != "keep" || act["python"] != "raise" || act["english"] != "add" {
		t.Errorf("actions: %v", act)
	}
	if r.Skills[0].Action != "add" {
		t.Error("new skills must come first")
	}
	if _, ok := r.Fields["city"]; ok {
		t.Error("filled field must not be overwritten")
	}
	if r.Fields["university"] == "" || r.Fields["course_year"] != "3" {
		t.Errorf("fields: %v", r.Fields)
	}
	if len(r.Experience) != 0 {
		t.Errorf("duplicate experience: %v", r.Experience)
	}
	s := resumeImportSummary(r, false)
	if !strings.Contains(s, "Новые навыки:") || !strings.Contains(s, "Повысить уровень: Python") {
		t.Errorf("summary: %s", s)
	}
}

func TestMergeResume(t *testing.T) {
	pr := ParsedResume{Skills: []ParsedResumeSkill{{Skill: "sql", Level: 3}}, City: "Казань"}
	lr := &llmResumeOut{City: "Москва", CourseYear: 9, University: "МГУ", Experience: []string{"ООО Х, аналитик"}}
	lr.Skills = append(lr.Skills, struct {
		Skill string `json:"skill"`
		Level int    `json:"level"`
	}{"sql", 1}, struct {
		Skill string `json:"skill"`
		Level int    `json:"level"`
	}{"python", 5})
	m := mergeResume(pr, lr)
	if m.City != "Казань" || m.University != "МГУ" || m.CourseYear != 0 {
		t.Errorf("fields: %+v", m)
	}
	if len(m.Skills) != 2 || m.Skills[0].Level != 3 || m.Skills[1].Level != 3 {
		t.Errorf("skills: %+v", m.Skills)
	}
	if len(m.Experience) != 1 {
		t.Errorf("experience: %v", m.Experience)
	}
}
