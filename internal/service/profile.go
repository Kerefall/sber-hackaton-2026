package service

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/pulse/career-assistant/internal/domain"
	"github.com/pulse/career-assistant/internal/matching"
	"github.com/pulse/career-assistant/internal/semantic"
)

// ProfilePatch — частичное обновление профиля (nil = не менять).
type ProfilePatch struct {
	University   *string              `json:"university"`
	Faculty      *string              `json:"faculty"`
	Specialty    *string              `json:"specialty"`
	CourseYear   *int                 `json:"course_year"`
	City         *string              `json:"city"`
	About        *string              `json:"about"`
	Goals        *string              `json:"goals"`
	Skills       *[]domain.SkillLevel `json:"skills"`
	Interests    *[]string            `json:"interests"`
	Values       *[]string            `json:"values"`
	Constraints  *[]string            `json:"constraints"`
	Experience   *[]string            `json:"experience"`
	PreferFormat *string              `json:"prefer_format"`
	WeeklyHours  *int                 `json:"weekly_hours"`
}

func (s *Service) GetProfile(ctx context.Context, userID string) (*domain.StudentProfile, error) {
	p, err := s.store.GetProfile(ctx, userID)
	if err != nil {
		return nil, err
	}
	as, err := s.store.ListAssessments(ctx, userID)
	if err != nil {
		return nil, err
	}
	ComputeCompleteness(p, hasSoftTest(as))
	return p, nil
}

func hasSoftTest(as []domain.Assessment) bool {
	for _, a := range as {
		if a.Kind == "soft_skills" {
			return true
		}
	}
	return false
}

func (s *Service) UpdateProfile(ctx context.Context, userID string, patch ProfilePatch) (*domain.StudentProfile, error) {
	cat, err := s.Catalog(ctx)
	if err != nil {
		return nil, err
	}
	return s.mutateProfile(ctx, userID, func(p *domain.StudentProfile) error { return applyPatch(cat, p, patch) })
}

func applyPatch(cat *matching.Catalog, p *domain.StudentProfile, patch ProfilePatch) error {
	set := func(dst *string, v *string) {
		if v != nil {
			*dst = strings.TrimSpace(*v)
		}
	}
	set(&p.University, patch.University)
	set(&p.Faculty, patch.Faculty)
	set(&p.Specialty, patch.Specialty)
	set(&p.City, patch.City)
	set(&p.About, patch.About)
	set(&p.Goals, patch.Goals)
	set(&p.PreferFormat, patch.PreferFormat)
	if patch.CourseYear != nil {
		if *patch.CourseYear < 0 || *patch.CourseYear > 6 {
			return fmt.Errorf("%w: course_year 0..6", domain.ErrValidation)
		}
		p.CourseYear = *patch.CourseYear
	}
	if patch.WeeklyHours != nil {
		if *patch.WeeklyHours < 0 || *patch.WeeklyHours > 60 {
			return fmt.Errorf("%w: weekly_hours 0..60", domain.ErrValidation)
		}
		p.WeeklyHours = *patch.WeeklyHours
	}
	if p.PreferFormat != "" && p.PreferFormat != "online" && p.PreferFormat != "offline" && p.PreferFormat != "any" {
		return fmt.Errorf("%w: prefer_format: online|offline|any", domain.ErrValidation)
	}
	if patch.Skills != nil {
		var skills []domain.SkillLevel
		for _, sk := range *patch.Skills {
			if sk.Level < 0 || sk.Level > 5 {
				return fmt.Errorf("%w: уровень навыка 0..5", domain.ErrValidation)
			}
			if id, ok := cat.NormalizeSkill(sk.Skill); ok {
				sk.Skill = id
			}
			if sk.Source == "" || sk.Source == VerifiedSource {
				// «подтверждён» нельзя выставить вручную: метка сохраняется, только если уровень не меняли
				sk.Source = "self"
				for _, old := range p.Skills {
					if old.Skill == sk.Skill && old.Source == VerifiedSource && old.Level == sk.Level {
						sk.Source = VerifiedSource
					}
				}
			}
			skills = append(skills, sk)
		}
		p.Skills = skills
	}
	if patch.Interests != nil {
		p.Interests = *patch.Interests
	}
	if patch.Values != nil {
		p.Values = *patch.Values
	}
	if patch.Constraints != nil {
		p.Constraints = *patch.Constraints
	}
	if patch.Experience != nil {
		p.Experience = *patch.Experience
	}
	return nil
}

// mutateProfile — единственный путь изменения существующего профиля: fn получает свежую версию
// под блокировкой строки, полнота профиля пересчитывается там же. Так долгий ход чата
// (LLM думает секунды) не затирает правки, сделанные за это время в другом запросе.
func (s *Service) mutateProfile(ctx context.Context, userID string, fn func(*domain.StudentProfile) error) (*domain.StudentProfile, error) {
	as, err := s.store.ListAssessments(ctx, userID)
	if err != nil {
		return nil, err
	}
	soft := hasSoftTest(as)
	return s.store.UpdateProfile(ctx, userID, func(p *domain.StudentProfile) error {
		if fn != nil {
			if err := fn(p); err != nil {
				return err
			}
		}
		ComputeCompleteness(p, soft)
		return nil
	})
}

// ---------- Тесты ----------

type AssessmentInput struct {
	UserID     string             `json:"user_id"`
	Email      string             `json:"email"` // альтернатива user_id для внешних систем
	Source     string             `json:"source"`
	Kind       string             `json:"kind"`
	Scores     map[string]float64 `json:"scores"`
	ExternalID string             `json:"external_id"`
	TakenAt    string             `json:"taken_at"`
}

type AssessmentResult struct {
	Assessment  *domain.Assessment                    `json:"assessment"`
	Unmatched   []string                              `json:"unmatched_scales"`            // шкалы, которых нет в справочнике навыков
	Suggestions map[string][]semantic.SkillSuggestion `json:"scale_suggestions,omitempty"` // близкие навыки справочника
}

// AddAssessment принимает результаты теста из любой системы и приводит шкалы к справочнику.
// SelfReportedSource — источник самооценки, которую студент вносит сам.
const SelfReportedSource = "self-reported"

func (s *Service) AddAssessment(ctx context.Context, in AssessmentInput) (*AssessmentResult, error) {
	if in.UserID == "" && in.Email != "" {
		u, err := s.store.UserByEmail(ctx, in.Email)
		if err != nil {
			return nil, err
		}
		in.UserID = u.ID
	}
	if in.UserID == "" || len(in.Scores) == 0 {
		return nil, fmt.Errorf("%w: нужен user_id/email и непустые scores", domain.ErrValidation)
	}
	if in.Kind == "" {
		in.Kind = "soft_skills"
	}
	if in.Source == "" {
		in.Source = "manual"
	}
	cat, err := s.Catalog(ctx)
	if err != nil {
		return nil, err
	}
	norm := map[string]float64{}
	var unmatched []string
	for k, v := range in.Scores {
		if v < 0 || v > 100 {
			return nil, fmt.Errorf("%w: баллы должны быть в диапазоне 0..100 (или 0..5)", domain.ErrValidation)
		}
		if id, ok := cat.NormalizeSkill(k); ok {
			norm[id] = v
		} else {
			norm[k] = v
			unmatched = append(unmatched, k)
		}
	}
	a := &domain.Assessment{UserID: in.UserID, Source: in.Source, Kind: in.Kind, Scores: norm, ExternalID: in.ExternalID}
	if in.TakenAt != "" {
		if t, err := parseTime(in.TakenAt); err == nil {
			a.TakenAt = t
		}
	}
	a.Summary = summarizeScores(cat, norm)
	if err := s.store.AddAssessment(ctx, a); err != nil {
		return nil, err
	}
	// пересчитать полноту профиля
	if _, err := s.mutateProfile(ctx, in.UserID, nil); err != nil {
		s.log.Warn("recompute profile completeness", "err", err)
	}
	sort.Strings(unmatched)
	return &AssessmentResult{Assessment: a, Unmatched: unmatched, Suggestions: s.suggestSkills(ctx, unmatched)}, nil
}

func summarizeScores(cat *matching.Catalog, scores map[string]float64) string {
	type kv struct {
		k string
		v float64
	}
	var list []kv
	for k, v := range scores {
		if v <= 5 {
			v *= 20
		}
		list = append(list, kv{k, v})
	}
	sort.Slice(list, func(i, j int) bool { return list[i].v > list[j].v })
	var top, low []string
	for i, x := range list {
		if i < 3 && x.v >= 60 {
			top = append(top, cat.SkillName(x.k))
		}
	}
	for i := len(list) - 1; i >= 0 && len(low) < 2; i-- {
		if list[i].v < 50 {
			low = append(low, cat.SkillName(list[i].k))
		}
	}
	out := ""
	if len(top) > 0 {
		out = "сильные стороны: " + strings.Join(top, ", ")
	}
	if len(low) > 0 {
		if out != "" {
			out += "; "
		}
		out += "зоны роста: " + strings.Join(low, ", ")
	}
	return out
}

func (s *Service) ListAssessments(ctx context.Context, userID string) ([]domain.Assessment, error) {
	return s.store.ListAssessments(ctx, userID)
}

// ---------- Подбор ролей (без LLM) ----------

type MatchesResult struct {
	Completeness float64              `json:"profile_completeness"`
	Missing      []string             `json:"missing"`
	Matches      []matching.RoleMatch `json:"matches"`
}

func (s *Service) RoleMatches(ctx context.Context, userID string, limit int) (*MatchesResult, error) {
	cat, p, skills, _, err := s.studentContext(ctx, userID)
	if err != nil {
		return nil, err
	}
	ranked := matching.RankRolesWith(cat, p, skills, s.roleAffinity(ctx, cat, p, ""))
	if limit > 0 && len(ranked) > limit {
		ranked = ranked[:limit]
	}
	return &MatchesResult{Completeness: p.Completeness, Missing: p.Missing, Matches: ranked}, nil
}

// SkillRadar — навыки студента против требований роли (для визуализации «паутинкой»).
type RadarPoint struct {
	Skill    string  `json:"skill"`
	Name     string  `json:"name"`
	Category string  `json:"category"`
	Current  float64 `json:"current"`
	Required float64 `json:"required"`
}

func (s *Service) SkillRadar(ctx context.Context, userID, roleID string) ([]RadarPoint, error) {
	cat, _, skills, _, err := s.studentContext(ctx, userID)
	if err != nil {
		return nil, err
	}
	r := cat.Role(roleID)
	if r == nil {
		return nil, domain.ErrNotFound
	}
	out := make([]RadarPoint, 0, len(r.Skills))
	for _, rs := range r.Skills {
		out = append(out, RadarPoint{Skill: rs.Skill, Name: cat.SkillName(rs.Skill), Category: string(cat.Skills[rs.Skill].Category),
			Current: skills[rs.Skill], Required: rs.Level})
	}
	return out, nil
}

func (s *Service) studentContext(ctx context.Context, userID string) (*matching.Catalog, *domain.StudentProfile, map[string]float64, []domain.Assessment, error) {
	cat, err := s.Catalog(ctx)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	p, err := s.store.GetProfile(ctx, userID)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	as, err := s.store.ListAssessments(ctx, userID)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	ComputeCompleteness(p, hasSoftTest(as))
	if p.Ratings, err = s.store.RatingPrefs(ctx, userID); err != nil {
		return nil, nil, nil, nil, err
	}
	skills := matching.SkillMap(p, as, cat)
	// легаси-данные платформы: результаты тестов способностей сокращают число вопросов в диалоге
	if p.Abilities = s.abilityScores(ctx, userID); len(p.Abilities) > 0 {
		as = append(abilityAssessments(p.Abilities), as...)
	}
	return cat, p, skills, as, nil
}
