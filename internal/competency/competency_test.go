package competency

import (
	"testing"

	"github.com/pulse/career-assistant/internal/domain"
)

func name(s string) string { return s }

func TestModelShape(t *testing.T) {
	soft, digital := 0, 0
	seen := map[string]bool{}
	for _, c := range Model {
		if seen[c.ID] || len(c.Skills) == 0 {
			t.Fatalf("bad competency %+v", c)
		}
		seen[c.ID] = true
		switch c.Group {
		case Soft:
			soft++
		case Digital:
			digital++
		}
	}
	// слайд «Модель компетенций 2026»: шесть мягких и пять цифровых
	if soft != 6 || digital != 5 {
		t.Fatalf("soft %d digital %d", soft, digital)
	}
}

func TestAssess(t *testing.T) {
	skills := map[string]float64{"sql": 3, "python": 1, "excel": 2, "teamwork": 2}
	ab := map[string]domain.AbilityScore{"numeric": {Percentile: 80, Summary: "Числовая секция: 10 из 12"}}
	role := &domain.JobRole{Skills: []domain.RequiredSkill{{Skill: "sql", Level: 3}, {Skill: "infosec", Level: 2}, {Skill: "law", Level: 2}}}
	got := map[string]Score{}
	for _, s := range Assess(skills, ab, role, name) {
		got[s.ID] = s
	}
	data := got["ai_data"]
	// два сильнейших: числовой тест 80-й процентиль → 4.0 и SQL 3 → 3.5
	if data.Level == nil || *data.Level != 3.5 || data.Confidence != "medium" || len(data.Evidence) != 4 {
		t.Fatalf("ai_data %+v", data)
	}
	if data.Required != 3 || data.Gap != 0 {
		t.Fatalf("ai_data requirement %+v", data)
	}
	cyber := got["cybersecurity"]
	if cyber.Level != nil || cyber.Confidence != "none" || cyber.Gap != 2 {
		t.Fatalf("no data must stay unknown: %+v", cyber)
	}
	if c := got["collaboration"]; c.Level == nil || *c.Level != 2 || c.Confidence != "low" {
		t.Fatalf("collaboration %+v", c)
	}
	prof := ProfessionalSkills(role)
	if len(prof) != 1 || prof[0].Skill != "law" {
		t.Fatalf("professional %+v", prof)
	}
}
