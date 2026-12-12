package service

import (
	"context"

	"github.com/pulse/career-assistant/internal/competency"
	"github.com/pulse/career-assistant/internal/domain"
)

// ProfessionalSkill — профессиональный навык роли (вне мягких и цифровых компетенций модели).
type ProfessionalSkill struct {
	Skill    string  `json:"skill"`
	Name     string  `json:"name"`
	Required float64 `json:"required"`
	Current  float64 `json:"current"`
}

type CompetencyView struct {
	Model        string              `json:"model"`
	RoleID       string              `json:"role_id,omitempty"`
	RoleTitle    string              `json:"role_title,omitempty"`
	Competencies []competency.Score  `json:"competencies"`
	Professional []ProfessionalSkill `json:"professional,omitempty"`
	Unknown      int                 `json:"unknown"` // по скольким компетенциям данных пока нет
	Note         string              `json:"note"`
}

// CompetencyModel — компетенции модели Сбера 2026 и навыки, по которым о них судим.
func CompetencyModel() []competency.Competency { return competency.Model }

// MyCompetencies — профиль студента по модели компетенций; с roleID — рядом требования роли.
func (s *Service) MyCompetencies(ctx context.Context, userID, roleID string) (*CompetencyView, error) {
	cat, p, skills, _, err := s.studentContext(ctx, userID)
	if err != nil {
		return nil, err
	}
	var role *domain.JobRole
	if roleID != "" {
		if role = cat.Role(roleID); role == nil {
			return nil, domain.ErrNotFound
		}
	}
	v := &CompetencyView{Model: "Модель компетенций Сбера 2026"}
	v.Competencies = competency.Assess(skills, p.Abilities, role, cat.SkillName)
	for _, c := range v.Competencies {
		if c.Level == nil {
			v.Unknown++
		}
	}
	if role != nil {
		v.RoleID, v.RoleTitle = role.ID, role.Title
		for _, rs := range competency.ProfessionalSkills(role) {
			v.Professional = append(v.Professional, ProfessionalSkill{Skill: rs.Skill, Name: cat.SkillName(rs.Skill), Required: rs.Level, Current: skills[rs.Skill]})
		}
	}
	v.Note = "Уровень — по навыкам из профиля, тестов и диалога; «нет данных» значит, что мы пока не знаем, а не что навыка нет."
	return v, nil
}
