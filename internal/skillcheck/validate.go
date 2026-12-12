package skillcheck

import (
	"fmt"
	"strings"
	"unicode/utf8"
)

// Report — итог проверки задачи: ошибки блокируют одобрение, предупреждения — повод для правки.
type Report struct {
	Errors   []string `json:"errors"`
	Warnings []string `json:"warnings"`
}

func (r Report) OK() bool { return len(r.Errors) == 0 }

func norm(s string) string {
	return strings.Join(strings.Fields(strings.ReplaceAll(strings.ToLower(s), "ё", "е")), " ")
}

// Validate проверяет задачу перед одобрением: формат, 4 разных варианта, верный ответ,
// подсказку по длине, дубли среди existing (встроенных и уже одобренных задач того же навыка).
func Validate(q Question, existing []Question) Report {
	r := Report{Errors: []string{}, Warnings: []string{}}
	errf := func(f string, a ...any) { r.Errors = append(r.Errors, fmt.Sprintf(f, a...)) }
	warnf := func(f string, a ...any) { r.Warnings = append(r.Warnings, fmt.Sprintf(f, a...)) }
	length := func(name, s string, min, max int) {
		n := utf8.RuneCountInString(strings.TrimSpace(s))
		if n < min || n > max {
			errf("%s: от %d до %d символов, сейчас %d", name, min, max, n)
		}
	}
	if strings.TrimSpace(q.Skill) == "" {
		errf("не указан навык")
	}
	if q.Tier < MinTier || q.Tier > MaxTier {
		errf("уровень сложности: 2 (базовый), 3 (уверенный) или 4 (продвинутый)")
	}
	length("тема", q.Topic, 3, 80)
	length("условие", q.Text, 20, 1200)
	length("пояснение к ответу", q.Explain, 20, 1000)
	if len(q.Options) != 4 {
		errf("нужно ровно 4 варианта ответа, сейчас %d", len(q.Options))
	}
	seen := map[string]int{}
	for i, o := range q.Options {
		length(fmt.Sprintf("вариант %s", letter(i)), o, 1, 300)
		k := norm(o)
		if j, dup := seen[k]; dup && k != "" {
			errf("варианты %s и %s совпадают", letter(j), letter(i))
		}
		seen[k] = i
		if strings.Contains(k, "все перечисленн") || strings.Contains(k, "все варианты") || strings.Contains(k, "ничего из перечисленн") {
			warnf("вариант %s «%s» подсказывает ответ логикой, а не знанием — лучше заменить", letter(i), strings.TrimSpace(o))
		}
	}
	if q.Answer < 0 || q.Answer >= len(q.Options) {
		errf("не отмечен верный вариант")
	} else if len(q.Options) == 4 {
		correct := utf8.RuneCountInString(strings.TrimSpace(q.Options[q.Answer]))
		longest, shortest := 0, 1<<30
		for i, o := range q.Options {
			if i == q.Answer {
				continue
			}
			n := utf8.RuneCountInString(strings.TrimSpace(o))
			longest, shortest = max(longest, n), min(shortest, n)
		}
		switch {
		case correct > longest && float64(correct) >= 1.3*float64(longest) && correct-longest >= 10:
			warnf("верный вариант заметно длиннее остальных (%d против %d символов) — его угадают по длине; удлините неверные варианты", correct, longest)
		case correct < shortest && float64(correct) <= 0.6*float64(shortest) && shortest-correct >= 10:
			warnf("верный вариант заметно короче остальных (%d против %d символов) — его угадают по длине", correct, shortest)
		}
	}
	t := norm(q.Text)
	for _, e := range existing {
		if e.ID == q.ID || e.Skill != q.Skill {
			continue
		}
		et := norm(e.Text)
		switch {
		case et == t:
			errf("такая задача уже есть в банке (%s)", e.ID)
		case len([]rune(t)) > 60 && len([]rune(et)) > 60 && string([]rune(et)[:60]) == string([]rune(t)[:60]):
			warnf("условие похоже на задачу %s «%s…» — проверьте, что это не повтор", e.ID, string([]rune(e.Text)[:60]))
		}
	}
	return r
}
