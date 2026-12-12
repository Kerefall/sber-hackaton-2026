package matching

import (
	"math"

	"github.com/pulse/career-assistant/internal/ability"
	"github.com/pulse/career-assistant/internal/domain"
)

// aptitudeFit — насколько результаты тестов способностей подходят направлению роли (0..1)
// и фразы-объяснения. nil — тестов, важных для роли, у студента нет: оценка не меняется.
func aptitudeFit(ab map[string]domain.AbilityScore, area string) (float64, []string) {
	if len(ab) == 0 {
		return 0, nil
	}
	var sum float64
	var notes []string
	for _, t := range ability.Demand(area) {
		a, ok := ab[t]
		if !ok {
			continue
		}
		p := a.Percentile
		if p < 0 {
			p = a.Percent
		}
		sum += p / 100
		notes = append(notes, a.Summary)
	}
	if len(notes) == 0 {
		return 0, nil
	}
	return math.Min(1, sum/float64(len(notes))), notes
}

// MissingAbilityTests — секции, важные для направления роли, которых у студента нет.
func MissingAbilityTests(ab map[string]domain.AbilityScore, area string) []string {
	var out []string
	for _, t := range ability.Demand(area) {
		if _, ok := ab[t]; !ok {
			out = append(out, t)
		}
	}
	return out
}
