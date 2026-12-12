package matching

import (
	"math"
	"time"

	"github.com/pulse/career-assistant/internal/domain"
)

// Оценки студентов влияют на подбор двумя способами.
//  1. Личные: дизлайк курса, мероприятия или вакансии убирает их из новых планов этого студента,
//     лайк немного поднимает; оценка роли или траектории сдвигает балл роли.
//  2. Общие: курсы и мероприятия, которые многие студенты оценили плохо, предлагаются реже.
//     Чтобы один-два голоса не решали за всех, общий рейтинг начинает действовать с minVotes оценок
//     и сглаживается априорным «нейтрально».

// Prefs — личные сигналы студента из оценок.
type Prefs = domain.RatingPrefs

func sign(m map[string]int, id string) int { return m[id] }

// Rating — общая оценка объекта каталога студентами.
type Rating struct {
	Likes    int `json:"likes"`
	Dislikes int `json:"dislikes"`
}

const minVotes = 3

// Quality — сглаженная доля лайков (0..1, 0.5 — нейтрально); ok=false, если голосов мало.
func (r Rating) Quality() (float64, bool) {
	n := r.Likes + r.Dislikes
	if n < minVotes {
		return 0.5, false
	}
	return (float64(r.Likes) + 2) / (float64(n) + 4), true
}

// factor — множитель полезности: от 0.7 (все против) до 1.3 (все за).
func (r Rating) factor() float64 {
	q, ok := r.Quality()
	if !ok {
		return 1
	}
	return 0.7 + 0.6*q
}

// SetRatings прикрепляет к каталогу общие оценки (ключ — "course:<id>", "event:<id>").
func (c *Catalog) SetRatings(r map[string]Rating) {
	c.ratings = r
	c.RatingsAt = time.Now()
}

func (c *Catalog) Rating(kind, id string) Rating { return c.ratings[kind+":"+id] }

const (
	feedbackRoleLike    = 0.10
	feedbackRoleDislike = -0.30
	feedbackPlanLike    = 0.05
	feedbackPlanDislike = -0.15
)

// roleFeedback — сдвиг балла роли по оценкам студента.
func roleFeedback(p *Prefs, roleID string) float64 {
	if p == nil {
		return 0
	}
	d := 0.0
	switch sign(p.Roles, roleID) {
	case 1:
		d += feedbackRoleLike
	case -1:
		d += feedbackRoleDislike
	}
	switch sign(p.Plans, roleID) {
	case 1:
		d += feedbackPlanLike
	case -1:
		d += feedbackPlanDislike
	}
	return math.Round(d*100) / 100
}

// DislikedRoleIDs — роли, которые студент явно отметил как неинтересные.
func DislikedRoleIDs(p *Prefs) []string {
	if p == nil {
		return nil
	}
	var out []string
	for id, s := range p.Roles {
		if s < 0 {
			out = append(out, id)
		}
	}
	return out
}

// itemSign — личная оценка курса/мероприятия/вакансии.
func itemSign(p *Prefs, kind, id string) int {
	if p == nil {
		return 0
	}
	switch kind {
	case "course":
		return sign(p.Courses, id)
	case "event":
		return sign(p.Events, id)
	case "vacancy":
		return sign(p.Vacancies, id)
	}
	return 0
}

// PersonalSign — личная оценка студента: role, plan, course, event, vacancy (+1, −1 или 0).
func PersonalSign(p *Prefs, kind, id string) int {
	if p == nil {
		return 0
	}
	switch kind {
	case "role":
		return sign(p.Roles, id)
	case "plan":
		return sign(p.Plans, id)
	}
	return itemSign(p, kind, id)
}
