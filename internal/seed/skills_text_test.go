package seed

import (
	"testing"
	"time"

	"github.com/pulse/career-assistant/internal/skillcheck"
)

// Навыки с задачами находятся в тексте и в косвенных падежах: так чат понимает, какой навык проверить.
func TestCheckableSkillsFoundInText(t *testing.T) {
	cat, err := OfflineCatalog(time.Now())
	if err != nil {
		t.Fatal(err)
	}
	cases := map[string]string{
		"Хочу подтвердить навык Figma":                       "figma",
		"Проверь мой уровень по информационной безопасности": "infosec",
		"Дай задачи по компьютерным сетям":                   "networks",
		"Проверь мои знания графического дизайна":            "graphic_design",
		"Проверь мой уровень в машинном обучении":            "ml",
		"Дай задачи по финансовому анализу":                  "finance_basics",
	}
	for text, want := range cases {
		found := false
		for _, id := range cat.FindSkillsInText(text) {
			if id == want {
				found = true
			}
		}
		if !found {
			t.Errorf("%q: навык %s не найден, нашлись %v", text, want, cat.FindSkillsInText(text))
		}
		if !skillcheck.Has(want) {
			t.Errorf("для навыка %s нет задач", want)
		}
	}
	// Каждый профессиональный навык каталога можно подтвердить задачами.
	for id, s := range cat.Skills {
		if s.Category == "hard" && !skillcheck.Has(id) {
			t.Errorf("для профессионального навыка %s нет задач", id)
		}
	}
}
