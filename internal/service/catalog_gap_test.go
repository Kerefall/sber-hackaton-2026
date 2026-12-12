package service

import (
	"strings"
	"testing"
	"time"

	"github.com/pulse/career-assistant/internal/domain"
	"github.com/pulse/career-assistant/internal/matching"
)

func gapCatalog() *matching.Catalog {
	return matching.NewCatalog(
		[]domain.Skill{{ID: "sql", Name: "SQL"}, {ID: "vba", Name: "VBA", Aliases: []string{"vba", "макрос"}}},
		[]domain.JobRole{{ID: "r1", Title: "Аналитик"}},
		[]domain.Course{{ID: "c1", Title: "Основы SQL", IsActive: true, Skills: []domain.CourseSkill{{Skill: "sql", Gain: 1}}}},
		nil,
		[]domain.Vacancy{{ID: "v1", Title: "Стажёр-аналитик", Company: "Сбер", RoleID: "r1", IsActive: true, Skills: []domain.RequiredSkill{{Skill: "sql", Level: 2}}}})
}

func TestCatalogGap(t *testing.T) {
	c, now := gapCatalog(), time.Now()
	// контрольный вопрос кейса: элемента в каталоге нет
	ans, g := catalogGap(c, "Посоветуй курсы по VBA", nil, now)
	if g == nil || g.Kind != "course" || !strings.Contains(ans, "нет материалов по «VBA»") || !strings.Contains(ans, "не буду подставлять") {
		t.Fatalf("%q %+v", ans, g)
	}
	if ans, g := catalogGap(c, "Посоветуй курсы по SQL", nil, now); ans != "" || g != nil {
		t.Fatal("SQL has material")
	}
	if _, g := catalogGap(c, "Какие есть мероприятия по SQL?", nil, now); g == nil || g.Kind != "event" {
		t.Fatal("no events must be a gap")
	}
	if _, g := catalogGap(c, "Есть стажировки, где нужен VBA?", nil, now); g == nil || g.Kind != "vacancy" {
		t.Fatal("no vba internships")
	}
	ranked := []matching.RoleMatch{{RoleID: "r1"}}
	if ans, g := catalogGap(c, "Какие у вас есть стажировки?", ranked, now); g != nil || !strings.Contains(ans, "Стажёр-аналитик") {
		t.Fatalf("general internship question must list by profile: %q", ans)
	}
	if ans, _ := catalogGap(c, "Мне нравится SQL", nil, now); ans != "" {
		t.Fatal("not a catalog question")
	}
	if !strings.Contains(gapBlock(g), "НЕТ В КАТАЛОГЕ") || gapBlock(nil) != "" {
		t.Fatal("gap block")
	}
}
