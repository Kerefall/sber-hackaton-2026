package service

import (
	"context"
	"math"
	"sort"

	"github.com/pulse/career-assistant/internal/domain"
	"github.com/pulse/career-assistant/internal/matching"
	"github.com/pulse/career-assistant/internal/storage"
)

func (s *Service) Overview(ctx context.Context) (*storage.Overview, error) {
	return s.store.Overview(ctx)
}
func (s *Service) RoleStats(ctx context.Context) ([]storage.RoleStat, error) {
	return s.store.RoleStats(ctx)
}
func (s *Service) SkillGaps(ctx context.Context) ([]storage.GapStat, error) {
	return s.store.SkillGaps(ctx)
}
func (s *Service) CatalogDemand(ctx context.Context) ([]storage.ItemDemand, error) {
	return s.store.CatalogDemand(ctx)
}
func (s *Service) Funnel(ctx context.Context) (*storage.Funnel, error) { return s.store.Funnel(ctx) }
func (s *Service) LLMUsage(ctx context.Context) ([]storage.UsageStat, error) {
	return s.store.LLMUsageStats(ctx)
}
func (s *Service) SafetyFlags(ctx context.Context, onlyOpen bool) ([]domain.SafetyFlag, error) {
	return s.store.ListSafetyFlags(ctx, onlyOpen)
}
func (s *Service) ResolveSafetyFlag(ctx context.Context, id string) error {
	return s.store.ResolveSafetyFlag(ctx, id)
}

// CoverageReport — «дыры» каталога: навыки, которые требуют роли, но не развивает ни один курс;
// роли без мероприятий с экспертами и без стажировок. Подсказывает методистам, что добавить.
type CoverageReport struct {
	SkillsWithoutCourses []SkillCoverage `json:"skills_without_courses"`
	RolesWithoutEvents   []string        `json:"roles_without_events"`
	RolesWithoutVacancy  []string        `json:"roles_without_vacancies"`
	DemandedGapsNoCourse []string        `json:"student_gaps_without_courses"`
}

type SkillCoverage struct {
	Skill string   `json:"skill"`
	Name  string   `json:"name"`
	Roles []string `json:"required_by_roles"`
}

func (s *Service) CatalogCoverage(ctx context.Context) (*CoverageReport, error) {
	cat, err := s.Catalog(ctx)
	if err != nil {
		return nil, err
	}
	taught := map[string]bool{}
	for _, c := range cat.Courses {
		for _, cs := range c.Skills {
			taught[cs.Skill] = true
		}
	}
	need := map[string][]string{}
	rep := &CoverageReport{SkillsWithoutCourses: []SkillCoverage{}, RolesWithoutEvents: []string{}, RolesWithoutVacancy: []string{}, DemandedGapsNoCourse: []string{}}
	for _, r := range cat.Roles {
		for _, rs := range r.Skills {
			if !taught[rs.Skill] {
				need[rs.Skill] = append(need[rs.Skill], r.Title)
			}
		}
		hasEvent, hasVac := false, false
		for _, e := range cat.Events {
			hasEvent = hasEvent || contains(e.RoleIDs, r.ID)
		}
		for _, v := range cat.Vacancies {
			hasVac = hasVac || v.RoleID == r.ID
		}
		if !hasEvent {
			rep.RolesWithoutEvents = append(rep.RolesWithoutEvents, r.Title)
		}
		if !hasVac {
			rep.RolesWithoutVacancy = append(rep.RolesWithoutVacancy, r.Title)
		}
	}
	for sk, roles := range need {
		rep.SkillsWithoutCourses = append(rep.SkillsWithoutCourses, SkillCoverage{Skill: sk, Name: cat.SkillName(sk), Roles: roles})
	}
	sort.Slice(rep.SkillsWithoutCourses, func(i, j int) bool {
		return len(rep.SkillsWithoutCourses[i].Roles) > len(rep.SkillsWithoutCourses[j].Roles)
	})
	gaps, err := s.store.SkillGaps(ctx)
	if err != nil {
		return nil, err
	}
	for _, g := range gaps {
		if !taught[g.Skill] {
			rep.DemandedGapsNoCourse = append(rep.DemandedGapsNoCourse, g.Name)
		}
	}
	return rep, nil
}

// StudentCard — всё о студенте для карьерного консультанта.
type StudentCard struct {
	User         *domain.User           `json:"user"`
	Profile      *domain.StudentProfile `json:"profile"`
	Assessments  []domain.Assessment    `json:"assessments"`
	Trajectories []domain.Trajectory    `json:"trajectories"`
	Sessions     []domain.ChatSession   `json:"sessions"`
	Risk         *StudentRisk           `json:"risk,omitempty"` // сигналы риска (если есть)
	Outcomes     []storage.Outcome      `json:"outcomes"`       // стажировки, офферы, работа
	PinnedNotes  []storage.StaffNote    `json:"pinned_notes"`   // закреплённые заметки кураторов
	OpenTasks    int                    `json:"open_tasks"`     // открытые задачи кураторов по студенту
}

func (s *Service) StudentCard(ctx context.Context, userID string) (*StudentCard, error) {
	u, err := s.store.UserByID(ctx, userID)
	if err != nil {
		return nil, err
	}
	p, err := s.GetProfile(ctx, userID)
	if err != nil {
		return nil, err
	}
	as, err := s.store.ListAssessments(ctx, userID)
	if err != nil {
		return nil, err
	}
	ts, err := s.ListTrajectories(ctx, userID, "")
	if err != nil {
		return nil, err
	}
	ss, err := s.store.ListSessions(ctx, userID)
	if err != nil {
		return nil, err
	}
	card := &StudentCard{User: u, Profile: p, Assessments: as, Trajectories: ts, Sessions: ss}
	if u.Role == domain.RoleStudent {
		if card.Risk, err = s.StudentRisk(ctx, userID); err != nil {
			return nil, err
		}
	}
	if card.Outcomes, err = s.store.ListOutcomes(ctx, userID); err != nil {
		return nil, err
	}
	card.PinnedNotes = []storage.StaffNote{}
	if u.Role == domain.RoleStudent {
		notes, err := s.store.StaffNotes(ctx, userID)
		if err != nil {
			return nil, err
		}
		for _, n := range notes {
			if n.Pinned {
				card.PinnedNotes = append(card.PinnedNotes, n)
			}
			if n.Kind == "task" && n.DoneAt == nil {
				card.OpenTasks++
			}
		}
	}
	return card, nil
}

// RatedItem — объект каталога с оценками студентов.
type RatedItem struct {
	Kind     string  `json:"kind"`
	ID       string  `json:"id"`
	Title    string  `json:"title"`
	Likes    int     `json:"likes"`
	Dislikes int     `json:"dislikes"`
	Quality  float64 `json:"quality"` // сглаженная доля лайков, 0.5 — нейтрально
	Affects  bool    `json:"affects"` // голосов достаточно, чтобы рейтинг влиял на подбор
	Effect   string  `json:"effect"`  // как рейтинг меняет подбор
}

// CatalogRatings — что студенты думают о курсах, мероприятиях, вакансиях и ролях; худшие сверху.
func (s *Service) CatalogRatings(ctx context.Context) ([]RatedItem, error) {
	rs, err := s.store.CatalogRatings(ctx)
	if err != nil {
		return nil, err
	}
	cat, err := s.Catalog(ctx)
	if err != nil {
		return nil, err
	}
	out := []RatedItem{}
	for _, r := range rs {
		it := RatedItem{Kind: r.Kind, ID: r.ID, Likes: r.Likes, Dislikes: r.Dislikes}
		switch r.Kind {
		case "course":
			if c := cat.Course(r.ID); c != nil {
				it.Title = c.Title
			}
		case "event":
			if e := cat.Event(r.ID); e != nil {
				it.Title = e.Title
			}
		case "vacancy":
			if v := cat.Vacancy(r.ID); v != nil {
				it.Title = v.Title
			}
		case "role", "plan":
			if ro := cat.Role(r.ID); ro != nil {
				it.Title = ro.Title
			}
		}
		q, ok := matching.Rating{Likes: r.Likes, Dislikes: r.Dislikes}.Quality()
		it.Quality = math.Round(q*100) / 100
		switch {
		case r.Kind != "course" && r.Kind != "event":
			it.Effect = "Влияет только на подбор для тех, кто оценил."
		case !ok:
			it.Effect = "Пока мало оценок — общий рейтинг не учитывается."
		case q < 0.45:
			it.Affects, it.Effect = true, "Предлагается реже из-за низких оценок."
		case q > 0.55:
			it.Affects, it.Effect = true, "Предлагается чаще благодаря высоким оценкам."
		default:
			it.Affects, it.Effect = true, "Оценки нейтральные."
		}
		out = append(out, it)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Quality != out[j].Quality {
			return out[i].Quality < out[j].Quality
		}
		return out[i].Dislikes > out[j].Dislikes
	})
	return out, nil
}
