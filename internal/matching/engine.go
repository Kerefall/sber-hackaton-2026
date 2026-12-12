package matching

import (
	"math"
	"sort"
	"strings"
	"time"

	"github.com/pulse/career-assistant/internal/domain"
)

// Веса итогового скора соответствия роли.
const (
	wHard     = 0.35
	wSoft     = 0.15
	wInterest = 0.35
	wValues   = 0.15
)

type RoleMatch struct {
	Role      *domain.JobRole     `json:"-"`
	RoleID    string              `json:"role_id"`
	Title     string              `json:"title"`
	Area      string              `json:"area"`
	Score     float64             `json:"score"`
	Breakdown map[string]float64  `json:"breakdown"`
	Gaps      []domain.SkillGap   `json:"gaps"`
	Strengths []string            `json:"strengths"`
	Matched   map[string][]string `json:"matched"` // interests / values, которые совпали
}

// SkillMap собирает итоговые уровни навыков студента: профиль + тесты (берётся максимум).
func SkillMap(p *domain.StudentProfile, assessments []domain.Assessment, cat *Catalog) map[string]float64 {
	m := map[string]float64{}
	for _, s := range p.Skills {
		id := s.Skill
		if norm, ok := cat.NormalizeSkill(s.Skill); ok {
			id = norm
		}
		m[id] = math.Max(m[id], s.Level)
	}
	for _, a := range assessments {
		for name, score := range a.Scores {
			id, ok := cat.NormalizeSkill(name)
			if !ok {
				continue
			}
			lvl := score / 20 // 0..100 → 0..5
			if score <= 5 {
				lvl = score // шкала уже 0..5
			}
			m[id] = math.Max(m[id], lvl)
		}
	}
	return m
}

// RankRoles считает соответствие студента каждой роли каталога.
func RankRoles(cat *Catalog, p *domain.StudentProfile, skills map[string]float64) []RoleMatch {
	return RankRolesWith(cat, p, skills, nil)
}

// RankRolesWith дополнительно учитывает семантическую близость (0..1) того, что студент
// рассказал о себе, к описанию роли. Она дополняет ключевые интересы: студент может описать
// интерес словами, которых нет в тегах роли («люблю копаться в цифрах» → аналитика).
func RankRolesWith(cat *Catalog, p *domain.StudentProfile, skills map[string]float64, semantic map[string]float64) []RoleMatch {
	liked := toSet(p.LikedRoles)
	disliked := toSet(p.DislikedRole)
	out := make([]RoleMatch, 0, len(cat.Roles))
	for i := range cat.Roles {
		r := &cat.Roles[i]
		m := RoleMatch{Role: r, RoleID: r.ID, Title: r.Title, Area: r.Area, Breakdown: map[string]float64{}, Matched: map[string][]string{}}

		var hardSum, hardW, softSum, softW float64
		for _, rs := range r.Skills {
			w := rs.Weight
			if w <= 0 {
				w = 0.5
			}
			cur := skills[rs.Skill]
			fit := 1.0
			if rs.Level > 0 {
				fit = math.Min(cur/rs.Level, 1)
			}
			if cat.IsSoft(rs.Skill) {
				softSum += w * fit
				softW += w
			} else {
				hardSum += w * fit
				hardW += w
			}
			if cur < rs.Level {
				m.Gaps = append(m.Gaps, domain.SkillGap{Skill: rs.Skill, Name: cat.SkillName(rs.Skill), Current: round1(cur), Required: rs.Level, Weight: w})
			} else if cur > 0 {
				m.Strengths = append(m.Strengths, cat.SkillName(rs.Skill))
			}
		}
		hard, soft := 0.5, 0.5
		if hardW > 0 {
			hard = hardSum / hardW
		}
		if softW > 0 {
			soft = softSum / softW
		}

		tags := append([]string{r.Area}, r.Tags...)
		interest := 0.3 // нейтрально, если интересы ещё неизвестны
		if len(p.Interests) > 0 {
			mt := overlap(tags, p.Interests)
			m.Matched["interests"] = mt
			interest = math.Min(float64(len(mt))/math.Min(3, float64(len(p.Interests))), 1)
		}
		if sem, ok := semantic[r.ID]; ok {
			m.Breakdown["semantic"] = round2(sem)
			if len(p.Interests) > 0 {
				interest = 0.65*interest + 0.35*sem
			} else {
				interest = 0.15 + 0.55*sem
			}
		}
		values := 0.5
		if len(p.Values) > 0 {
			mv := overlap(r.Values, p.Values)
			m.Matched["values"] = mv
			values = math.Min(float64(len(mv))/math.Min(2, float64(len(p.Values))), 1)
		}

		score := wHard*hard + wSoft*soft + wInterest*interest + wValues*values
		if liked[r.ID] {
			score += 0.15
			m.Breakdown["liked_in_dialog"] = 0.15
		}
		if disliked[r.ID] {
			score -= 0.4
			m.Breakdown["disliked_in_dialog"] = -0.4
		}
		if fit, notes := aptitudeFit(p.Abilities, r.Area); notes != nil {
			// результаты тестов способностей слегка сдвигают оценку: ±0.04 максимум
			adj := round2(0.08 * (fit - 0.5))
			score += adj
			m.Breakdown["aptitude"] = round2(fit)
			m.Matched["aptitude"] = notes
		}
		if d := roleFeedback(p.Ratings, r.ID); d != 0 {
			score += d
			m.Breakdown["feedback"] = d
		}
		m.Breakdown["hard_skills"] = round2(hard)
		m.Breakdown["soft_skills"] = round2(soft)
		m.Breakdown["interests"] = round2(interest)
		m.Breakdown["values"] = round2(values)
		m.Score = round2(math.Max(0, math.Min(1, score)))

		sort.Slice(m.Gaps, func(a, b int) bool {
			return m.Gaps[a].Weight*(m.Gaps[a].Required-m.Gaps[a].Current) > m.Gaps[b].Weight*(m.Gaps[b].Required-m.Gaps[b].Current)
		})
		out = append(out, m)
	}
	sort.SliceStable(out, func(a, b int) bool { return out[a].Score > out[b].Score })
	return out
}

type Pick struct {
	RoleMatch
	Kind domain.TrajectoryKind `json:"kind"`
}

// SelectDiverse выбирает до n ролей разного характера:
// ближайшую, «на вырост» (сильный интерес при большем разрыве) и альтернативную (другое направление).
func SelectDiverse(ranked []RoleMatch, n int, disliked []string) []Pick {
	bad := toSet(disliked)
	var pool []RoleMatch
	for _, r := range ranked {
		if !bad[r.RoleID] {
			pool = append(pool, r)
		}
	}
	if len(pool) == 0 || n <= 0 {
		return nil
	}
	used := map[string]bool{}
	areas := map[string]bool{}
	var picks []Pick
	add := func(r RoleMatch, k domain.TrajectoryKind) {
		used[r.RoleID] = true
		areas[r.Area] = true
		picks = append(picks, Pick{RoleMatch: r, Kind: k})
	}

	add(pool[0], domain.TrajectoryNearest)

	if len(picks) < n {
		best, bestV := -1, -1.0
		for i, r := range pool {
			if used[r.RoleID] {
				continue
			}
			// мотивация важнее текущих навыков: интерес и ценности + бонус за масштаб роста
			v := 0.55*r.Breakdown["interests"] + 0.25*r.Breakdown["values"] + 0.2*(1-r.Breakdown["hard_skills"]) + r.Breakdown["liked_in_dialog"]
			if v > bestV {
				best, bestV = i, v
			}
		}
		if best >= 0 {
			add(pool[best], domain.TrajectoryGrowth)
		}
	}
	for len(picks) < n {
		found := false
		for _, r := range pool {
			if !used[r.RoleID] && !areas[r.Area] {
				add(r, domain.TrajectoryAlternative)
				found = true
				break
			}
		}
		if !found {
			for _, r := range pool {
				if !used[r.RoleID] {
					add(r, domain.TrajectoryAlternative)
					found = true
					break
				}
			}
		}
		if !found {
			break
		}
	}
	return picks
}

// ---------- Подбор элементов каталога под разрывы ----------

type CourseRec struct {
	Course  *domain.Course `json:"-"`
	ID      string         `json:"id"`
	Title   string         `json:"title"`
	Covers  []string       `json:"covers"`
	Hours   int            `json:"hours"`
	Utility float64        `json:"utility"`
}

// PickCourses — жадное покрытие разрывов курсами с учётом длительности, формата и общих оценок студентов.
func PickCourses(cat *Catalog, gaps []domain.SkillGap, prefFormat string, limit int) []CourseRec {
	return pickCourses(cat, gaps, prefFormat, nil, limit)
}

// PickCoursesFor — то же с учётом личных оценок: курсы с дизлайком не предлагаются, с лайком — чуть выше.
func PickCoursesFor(cat *Catalog, gaps []domain.SkillGap, p *domain.StudentProfile, limit int) []CourseRec {
	if p == nil {
		return pickCourses(cat, gaps, "", nil, limit)
	}
	return pickCourses(cat, gaps, p.PreferFormat, p.Ratings, limit)
}

func pickCourses(cat *Catalog, gaps []domain.SkillGap, prefFormat string, prefs *Prefs, limit int) []CourseRec {
	remaining := map[string]float64{}
	weight := map[string]float64{}
	for _, g := range gaps {
		remaining[g.Skill] = g.Required - g.Current
		weight[g.Skill] = g.Weight
	}
	used := map[string]bool{}
	var out []CourseRec
	for len(out) < limit {
		var best *domain.Course
		bestU := 0.0
		var bestCovers []string
		for i := range cat.Courses {
			c := &cat.Courses[i]
			mine := itemSign(prefs, "course", c.ID)
			if used[c.ID] || mine < 0 {
				continue
			}
			u := 0.0
			var covers []string
			var relevantGain, totalGain float64
			for _, cs := range c.Skills {
				gain := cs.Gain
				if gain <= 0 {
					gain = 1
				}
				totalGain += gain
				if _, isGap := weight[cs.Skill]; isGap {
					relevantGain += gain
				}
				if rem := remaining[cs.Skill]; rem > 0 {
					u += weight[cs.Skill] * math.Min(gain, rem)
					covers = append(covers, cs.Skill)
				}
			}
			if u == 0 {
				continue
			}
			// курс, большая часть которого не про эту роль, менее полезен
			u *= relevantGain / totalGain
			u /= 1 + float64(c.DurationHours)/60
			if prefFormat != "" && prefFormat != "any" && c.Format != prefFormat && c.Format != "hybrid" {
				if prefFormat == "online" {
					continue // очный курс студенту, который может только онлайн, не подходит
				}
				u *= 0.6
			}
			u *= cat.Rating("course", c.ID).factor()
			if mine > 0 {
				u *= 1.15
			}
			if u > bestU {
				best, bestU, bestCovers = c, u, covers
			}
		}
		if best == nil {
			break
		}
		used[best.ID] = true
		for _, cs := range best.Skills {
			if remaining[cs.Skill] > 0 {
				g := cs.Gain
				if g <= 0 {
					g = 1
				}
				remaining[cs.Skill] -= g
			}
		}
		out = append(out, CourseRec{Course: best, ID: best.ID, Title: best.Title, Covers: bestCovers, Hours: best.DurationHours, Utility: round2(bestU)})
	}
	return out
}

// PickEvents — ближайшие мероприятия с экспертами по роли или по навыкам-разрывам.
// Мероприятия с личным дизлайком пропускаются, общий рейтинг сдвигает порядок.
// Если студент учится только онлайн, очные мероприятия не предлагаются.
func PickEvents(cat *Catalog, roleID string, gaps []domain.SkillGap, horizon time.Duration, limit int, p *domain.StudentProfile) []*domain.Event {
	var prefs *Prefs
	onlineOnly := false
	if p != nil {
		prefs, onlineOnly = p.Ratings, p.PreferFormat == "online"
	}
	gapSet := map[string]bool{}
	for _, g := range gaps {
		gapSet[g.Skill] = true
	}
	type scored struct {
		e *domain.Event
		s float64
	}
	var list []scored
	deadline := time.Now().Add(horizon)
	for i := range cat.Events {
		e := &cat.Events[i]
		mine := itemSign(prefs, "event", e.ID)
		if e.StartsAt.After(deadline) || mine < 0 || (onlineOnly && e.Format == "offline") {
			continue
		}
		s := 0.0
		for _, r := range e.RoleIDs {
			if r == roleID {
				s += 2
			}
		}
		for _, sk := range e.Skills {
			if gapSet[sk] {
				s += 0.7
			}
		}
		if s > 0 {
			s *= cat.Rating("event", e.ID).factor()
			if mine > 0 {
				s += 0.5
			}
			list = append(list, scored{e, s})
		}
	}
	sort.SliceStable(list, func(a, b int) bool {
		if list[a].s != list[b].s {
			return list[a].s > list[b].s
		}
		return list[a].e.StartsAt.Before(list[b].e.StartsAt)
	})
	var out []*domain.Event
	for i := 0; i < len(list) && i < limit; i++ {
		out = append(out, list[i].e)
	}
	sort.Slice(out, func(a, b int) bool { return out[a].StartsAt.Before(out[b].StartsAt) })
	return out
}

type VacancyRec struct {
	Vacancy  *domain.Vacancy `json:"-"`
	ID       string          `json:"id"`
	Title    string          `json:"title"`
	Company  string          `json:"company"`
	Coverage float64         `json:"coverage"`
}

// PickVacancies — стажировки и junior-вакансии роли, отсортированные по покрытию навыков студента.
func PickVacancies(cat *Catalog, roleID string, skills map[string]float64, p *domain.StudentProfile, limit int) []VacancyRec {
	var out []VacancyRec
	for i := range cat.Vacancies {
		v := &cat.Vacancies[i]
		mine := itemSign(p.Ratings, "vacancy", v.ID)
		if v.RoleID != roleID || mine < 0 {
			continue
		}
		var sum, w float64
		for _, rs := range v.Skills {
			ww := rs.Weight
			if ww <= 0 {
				ww = 0.5
			}
			fit := 1.0
			if rs.Level > 0 {
				fit = math.Min(skills[rs.Skill]/rs.Level, 1)
			}
			sum += ww * fit
			w += ww
		}
		cov := 0.5
		if w > 0 {
			cov = sum / w
		}
		if p.City != "" && v.City != "" && !strings.EqualFold(p.City, v.City) && v.Format != "remote" && v.Format != "online" {
			cov *= 0.7
		}
		if v.Level == "internship" {
			cov += 0.1 // стажировка — более реалистичный первый шаг
		}
		if mine > 0 {
			cov += 0.05
		}
		out = append(out, VacancyRec{Vacancy: v, ID: v.ID, Title: v.Title, Company: v.Company, Coverage: round2(cov)})
	}
	sort.SliceStable(out, func(a, b int) bool { return out[a].Coverage > out[b].Coverage })
	if len(out) > limit {
		out = out[:limit]
	}
	return out
}

func toSet(xs []string) map[string]bool {
	m := make(map[string]bool, len(xs))
	for _, x := range xs {
		m[x] = true
	}
	return m
}

func round1(f float64) float64 { return math.Round(f*10) / 10 }
func round2(f float64) float64 { return math.Round(f*100) / 100 }
