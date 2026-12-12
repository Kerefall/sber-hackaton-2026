package matching

import (
	"strings"
	"testing"

	"github.com/pulse/career-assistant/internal/domain"
)

// FuzzPersonalHook: цитата — всегда кусок рассказа студента и без отрицаний.
func FuzzPersonalHook(f *testing.F) {
	f.Add("Придумываю настольные игры, не люблю отчёты", "SMM")
	f.Add("", "")
	f.Add("Ё-моё, CTF!!! — и Linux", "Безопасность Linux")
	f.Fuzz(func(t *testing.T, about, title string) {
		r := &domain.JobRole{Title: title, Description: title, Skills: []domain.RequiredSkill{{Skill: "creativity"}}}
		hook, _ := PersonalHook(nil, r, &domain.StudentProfile{About: about})
		if hook == "" {
			return
		}
		if hasNegation(hook) {
			t.Fatalf("цитата с отрицанием: %q", hook)
		}
		if !strings.Contains(strings.ToLower(about), strings.ToLower(hook)) {
			t.Fatalf("цитаты %q нет в рассказе %q", hook, about)
		}
	})
}
