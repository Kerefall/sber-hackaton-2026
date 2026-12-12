package service

import (
	"strings"
	"testing"

	"github.com/pulse/career-assistant/internal/domain"
	"github.com/pulse/career-assistant/internal/semantic"
)

func TestPositiveTextDropsNegatedClauses(t *testing.T) {
	got := positiveText("Мне нравится анализировать данные, но продажи я не люблю")
	if !strings.Contains(got, "анализировать данные") || strings.Contains(got, "продажи") {
		t.Fatalf("got %q", got)
	}
}

func TestStudentTextUsesProfileAndMessage(t *testing.T) {
	p := &domain.StudentProfile{Specialty: "Прикладная математика", Interests: []string{"дизайн"}}
	got := studentText(p, "Хочу рисовать интерфейсы. Терпеть не могу бухгалтерию")
	for _, want := range []string{"Прикладная математика", "дизайн", "рисовать интерфейсы"} {
		if !strings.Contains(got, want) {
			t.Fatalf("missing %q in %q", want, got)
		}
	}
	if strings.Contains(got, "бухгалтер") {
		t.Fatalf("negated clause leaked: %q", got)
	}
}

func TestCatalogAnswerListsOnlyRequestedKind(t *testing.T) {
	hits := []semantic.Result{
		{Kind: semantic.KindRole, Title: "UX/UI-дизайнер"},
		{Kind: semantic.KindCourse, Title: "Figma с нуля", Item: &domain.Course{Provider: "Пульс", DurationHours: 24, Format: "online"}},
	}
	ans := catalogAnswer("Какие курсы есть по дизайну?", hits)
	if !strings.Contains(ans, "Figma с нуля") || strings.Contains(ans, "UX/UI-дизайнер") {
		t.Fatalf("got %q", ans)
	}
	if catalogAnswer("Мне нравится дизайн", hits) != "" {
		t.Fatal("no direct catalog question — no catalog answer")
	}
	if catalogAnswer("Какие есть стажировки?", hits) != "" {
		t.Fatal("no vacancies found — fall back to the usual reply")
	}
}

func TestStripRequestWords(t *testing.T) {
	if got := stripRequestWords("Какие курсы есть по дизайну интерфейсов?"); got != "по дизайну интерфейсов" {
		t.Fatalf("got %q", got)
	}
}
