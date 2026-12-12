package service

import (
	"strings"
	"testing"
	"time"

	"github.com/pulse/career-assistant/internal/domain"
	"github.com/pulse/career-assistant/internal/matching"
)

func TestBuildResume(t *testing.T) {
	cat := vacancyCatalog()
	p := &domain.StudentProfile{University: "УрФУ", Faculty: "ИРИТ", Specialty: "Прикладная информатика", CourseYear: 3, City: "Екатеринбург",
		Experience: []string{"Помогал кафедре с отчётами в Excel"}}
	skills := map[string]float64{"sql": 3, "excel": 4, "python": 1, "communication": 3.2, "english": 0.5}
	items := []domain.PortfolioItem{
		{Kind: "project", Title: "Дашборд продаж", Description: "Анализ выгрузки магазина", Skills: []string{"sql", "data_viz"}, OccurredAt: time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC)},
		{Kind: "course", Title: "SQL с нуля", Description: "12 ч", OccurredAt: time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC)},
		{Kind: "project", Title: "Скрытый", Hidden: true},
	}
	var target *matching.RoleMatch
	for _, m := range matching.RankRolesWith(cat, p, skills, nil) {
		if m.RoleID == "r-da" {
			m := m
			target = &m
		}
	}
	r := buildResume(cat, &domain.User{FullName: "Алина Демо", Email: "a@b.c"}, p, skills, items, target)
	if r.Headline != "Стажёр / junior — Аналитик данных" {
		t.Errorf("headline: %q", r.Headline)
	}
	// навыки целевой роли идут первыми, уровень ниже 1 не показываем
	if len(r.HardSkills) < 3 || r.HardSkills[0].ID != "sql" || !r.HardSkills[0].ForRole || r.HardSkills[1].ID != "python" {
		t.Errorf("hard skills order: %+v", r.HardSkills)
	}
	for _, s := range r.HardSkills {
		if s.ID == "english" {
			t.Error("level < 1 must be hidden")
		}
	}
	if len(r.SoftSkills) != 1 || r.SoftSkills[0].Label != "уверенный" {
		t.Errorf("soft: %+v", r.SoftSkills)
	}
	if len(r.Projects) != 1 || len(r.Courses) != 1 || len(r.Experience) != 1 {
		t.Errorf("sections: %d projects, %d courses, %d exp", len(r.Projects), len(r.Courses), len(r.Experience))
	}
	if !strings.Contains(r.Summary, "Учусь на 3 курсе (Прикладная информатика)") || !strings.Contains(r.Summary, "1 проект и 1 пройденный курс") {
		t.Errorf("summary: %s", r.Summary)
	}
	if len(r.Tips) == 0 || !strings.Contains(r.Tips[0], "нет ссылки") {
		t.Errorf("tips: %v", r.Tips)
	}
	md := ResumeMarkdown(r)
	for _, want := range []string{"# Алина Демо", "## Образование\n\nУрФУ, ИРИТ, Прикладная информатика, 3 курс", "- SQL — уверенный", "- **Дашборд продаж** (10.2026) — Анализ выгрузки магазина", "Навыки: SQL, Визуализация данных"} {
		if !strings.Contains(md, want) {
			t.Errorf("markdown has no %q:\n%s", want, md)
		}
	}
	if strings.Contains(md, "Скрытый") {
		t.Error("hidden item in resume")
	}
}
