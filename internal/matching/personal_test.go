package matching

import (
	"strings"
	"testing"

	"github.com/pulse/career-assistant/internal/domain"
)

func TestPersonalHook(t *testing.T) {
	analyst := &domain.JobRole{Title: "Финансовый аналитик", Description: "Готовит отчёты и модели по цифрам компании",
		Skills: []domain.RequiredSkill{{Skill: "excel"}, {Skill: "critical_thinking"}}}
	smm := &domain.JobRole{Title: "SMM-специалист", Description: "Ведёт соцсети бренда",
		Skills: []domain.RequiredSkill{{Skill: "smm"}, {Skill: "creativity"}}}

	// фраза с отрицанием не годится в довод «за», даже если в ней слова роли
	p := &domain.StudentProfile{About: "Сидеть весь день над отчётами не хочу, люблю копаться в цифрах"}
	hook, skill := PersonalHook(nil, analyst, p)
	if hook != "люблю копаться в цифрах" || skill != "" {
		t.Fatalf("прямое совпадение без отрицания: %q %q", hook, skill)
	}
	p = &domain.StudentProfile{About: "Отчёты не люблю"}
	if hook, _ := PersonalHook(nil, analyst, p); hook != "" {
		t.Fatalf("отрицание: %q", hook)
	}
	// перенос умения: слов роли нет, но занятие тренирует навык роли
	p = &domain.StudentProfile{About: "Придумываю настольные игры для друзей"}
	hook, skill = PersonalHook(nil, smm, p)
	if hook != "придумываю настольные игры для друзей" || skill != "creativity" {
		t.Fatalf("перенос умения: %q %q", hook, skill)
	}
	// ничего общего — без натянутых цитат
	p = &domain.StudentProfile{About: "Хожу в походы по выходным"}
	if hook, _ := PersonalHook(nil, smm, p); hook != "" {
		t.Fatalf("натянутая цитата: %q", hook)
	}
	// аббревиатура в начале фразы остаётся заглавной
	if got := lowerFirstWord("CTF по выходным"); !strings.HasPrefix(got, "CTF") {
		t.Fatalf("аббревиатура: %q", got)
	}
	if got := lowerFirstWord("Пишу тексты"); got != "пишу тексты" {
		t.Fatalf("строчная: %q", got)
	}
}
