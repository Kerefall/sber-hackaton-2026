// Package competency — модель компетенций Сбера 2026 («Ориентир для глубокого понимания человека»):
// мягкие навыки, цифровые навыки и профессиональные навыки, специфичные для каждой роли.
//
// Компетенция модели — группа навыков справочника каталога. Уровень компетенции студента
// оценивается по навыкам, о которых есть данные; если данных нет, это показывается явно,
// а не заменяется догадкой.
package competency

import (
	"math"
	"sort"

	"github.com/pulse/career-assistant/internal/domain"
)

type Group string

const (
	Soft         Group = "soft"         // «Мягкие» навыки
	Digital      Group = "digital"      // Цифровые навыки
	Professional Group = "professional" // Профессиональные навыки — специфичны для каждой роли
)

// Competency — компетенция модели и навыки справочника, по которым о ней судим.
type Competency struct {
	ID      string   `json:"id"`
	Name    string   `json:"name"`
	Group   Group    `json:"group"`
	Skills  []string `json:"skills"`
	Ability string   `json:"ability,omitempty"` // секция теста способностей, которая тоже говорит о компетенции
}

// Model — компетенции в порядке слайда «Модель компетенций 2026».
var Model = []Competency{
	{ID: "systems_thinking", Name: "Системное мышление, решение проблем", Group: Soft, Skills: []string{"critical_thinking", "attention_to_detail"}, Ability: "logic"},
	{ID: "results", Name: "Управление результатом и ответственность", Group: Soft, Skills: []string{"responsibility", "time_management"}},
	{ID: "self_management", Name: "Управление собой и жизнестойкость", Group: Soft, Skills: []string{"stress_resistance", "adaptability"}},
	{ID: "collaboration", Name: "Сотрудничество", Group: Soft, Skills: []string{"teamwork", "communication", "negotiation"}},
	{ID: "team_development", Name: "Развитие и мотивация команды", Group: Soft, Skills: []string{"leadership", "presentation", "teaching"}},
	{ID: "client_centricity", Name: "Клиентоцентричность", Group: Soft, Skills: []string{"client_focus", "empathy", "sales"}},
	{ID: "platform_it", Name: "Платформа и ИТ-архитектура", Group: Digital, Skills: []string{"backend", "java", "javascript", "react", "android", "ios", "cpp", "embedded", "linux", "networks", "devops", "system_analysis"}},
	{ID: "product_development", Name: "Развитие продуктов", Group: Digital, Skills: []string{"product_management", "business_analysis", "ux_research", "ui_design", "figma", "project_management", "marketing_analytics"}},
	{ID: "ai_data", Name: "AI и работа с данными", Group: Digital, Skills: []string{"python", "sql", "ml", "statistics", "data_viz", "bigdata", "excel", "vba"}, Ability: "numeric"},
	{ID: "tech_application", Name: "Применение технологий", Group: Digital, Skills: []string{"git", "testing", "robotics", "graphic_design", "video_editing", "smm", "copywriting"}},
	{ID: "cybersecurity", Name: "Кибербезопасность", Group: Digital, Skills: []string{"infosec", "pentest"}},
}

var bySkill = func() map[string][]string {
	m := map[string][]string{}
	for _, c := range Model {
		for _, s := range c.Skills {
			m[s] = append(m[s], c.ID)
		}
	}
	return m
}()

// Of — к каким компетенциям модели относится навык (пусто — профессиональный навык роли).
func Of(skill string) []string { return bySkill[skill] }

// Score — оценка компетенции студента.
type Score struct {
	ID         string   `json:"id"`
	Name       string   `json:"name"`
	Group      Group    `json:"group"`
	Level      *float64 `json:"level"`      // 0..5; nil — данных нет
	Confidence string   `json:"confidence"` // none | low | medium
	Evidence   []string `json:"evidence"`   // на чём основана оценка
	Required   float64  `json:"required,omitempty"`
	Gap        float64  `json:"gap,omitempty"`
}

// SkillName — как назвать навык в объяснении.
type SkillName func(id string) string

// Assess оценивает компетенции модели: среднее двух сильнейших навыков группы, о которых есть данные,
// плюс результат секции теста способностей (процентиль, переведённый в шкалу 0..5).
// role != nil добавляет требуемый ролью уровень и разрыв.
func Assess(skills map[string]float64, ab map[string]domain.AbilityScore, role *domain.JobRole, name SkillName) []Score {
	req := map[string]float64{}
	if role != nil {
		for _, rs := range role.Skills {
			for _, c := range Of(rs.Skill) {
				req[c] = math.Max(req[c], rs.Level)
			}
		}
	}
	var out []Score
	for _, c := range Model {
		sc := Score{ID: c.ID, Name: c.Name, Group: c.Group, Confidence: "none", Evidence: []string{}}
		var levels []float64
		for _, s := range c.Skills {
			if v, ok := skills[s]; ok && v > 0 {
				levels = append(levels, v)
				sc.Evidence = append(sc.Evidence, name(s))
			}
		}
		if a, ok := ab[c.Ability]; ok && c.Ability != "" {
			p := a.Percentile
			if p < 0 {
				p = a.Percent
			}
			levels = append(levels, math.Round(p/20*10)/10)
			sc.Evidence = append(sc.Evidence, a.Summary)
		}
		if len(levels) > 0 {
			sort.Sort(sort.Reverse(sort.Float64Slice(levels)))
			n := min(2, len(levels))
			var sum float64
			for _, v := range levels[:n] {
				sum += v
			}
			lvl := math.Round(sum/float64(n)*10) / 10
			sc.Level = &lvl
			sc.Confidence = "low"
			if len(levels) >= 2 {
				sc.Confidence = "medium"
			}
		}
		if r := req[c.ID]; r > 0 {
			sc.Required = r
			cur := 0.0
			if sc.Level != nil {
				cur = *sc.Level
			}
			sc.Gap = math.Max(0, math.Round((r-cur)*10)/10)
		}
		out = append(out, sc)
	}
	return out
}

// ProfessionalSkills — профессиональные навыки роли: требования, не входящие в мягкие и цифровые компетенции.
func ProfessionalSkills(role *domain.JobRole) []domain.RequiredSkill {
	var out []domain.RequiredSkill
	for _, rs := range role.Skills {
		if len(Of(rs.Skill)) == 0 {
			out = append(out, rs)
		}
	}
	return out
}
