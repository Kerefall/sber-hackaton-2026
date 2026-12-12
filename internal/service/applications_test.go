package service

import (
	"strings"
	"testing"
	"time"

	"github.com/pulse/career-assistant/internal/domain"
	"github.com/pulse/career-assistant/internal/storage"
)

func hist(sts ...string) []storage.StatusChange {
	out := make([]storage.StatusChange, 0, len(sts))
	for _, s := range sts {
		out = append(out, storage.StatusChange{Status: s, At: time.Now()})
	}
	return out
}

func TestMissingOutcomes(t *testing.T) {
	cases := []struct {
		hist []string
		kind string
		had  []string
		want string
	}{
		{[]string{"applied"}, "job", nil, ""},
		{[]string{"applied", "interview"}, "job", nil, "interview"},
		{[]string{"applied", "offer"}, "job", nil, "interview,offer"}, // оффер без собеседования в трекере — собеседование было
		{[]string{"applied", "interview", "offer", "accepted"}, "internship", []string{"interview"}, "offer,internship"},
		{[]string{"applied", "interview", "rejected"}, "job", []string{"interview"}, ""},
		{[]string{"applied", "interview", "offer", "accepted"}, "job", []string{"interview", "offer", "job"}, ""},
	}
	for _, c := range cases {
		got := missingOutcomes(&storage.Application{History: hist(c.hist...), Kind: c.kind, OutcomeKinds: c.had})
		if strings.Join(got, ",") != c.want {
			t.Errorf("%v (%v): ожидали %q, получили %v", c.hist, c.had, c.want, got)
		}
	}
}

func TestApplicationViewHints(t *testing.T) {
	now := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)
	old := storage.Application{Status: "applied", StatusChangedAt: now.Add(-12 * 24 * time.Hour), Company: "Альфа"}
	v := applicationView(old, nil, false, now)
	if !v.Waiting || v.DaysInStatus != 12 || !strings.Contains(v.Hint, "12 дней") {
		t.Fatalf("давний отклик: %+v", v)
	}
	soon := now.Add(26 * time.Hour)
	withStep := old
	withStep.NextStepAt, withStep.NextStep = &soon, "собеседование с командой"
	v = applicationView(withStep, nil, false, now)
	if v.Waiting || !strings.HasPrefix(v.Hint, "Собеседование с командой — ") {
		t.Fatalf("назначенный шаг важнее ожидания: %+v", v)
	}
	saved := storage.Application{Status: "saved", StatusChangedAt: now, VacancyID: "x"}
	if v := applicationView(saved, nil, true, now); !v.VacancyClosed || !strings.Contains(v.Hint, "закрыта") {
		t.Fatalf("снятая вакансия: %+v", v)
	}
	if v := applicationView(saved, &domain.Vacancy{IsActive: true}, true, now); v.VacancyClosed {
		t.Fatalf("активная вакансия не закрыта: %+v", v)
	}
	fresh := storage.Application{Status: "applied", StatusChangedAt: now.Add(-3 * 24 * time.Hour)}
	if v := applicationView(fresh, nil, false, now); v.Waiting || v.Hint != "" {
		t.Fatalf("свежий отклик: %+v", v)
	}
}

func TestParseNextStep(t *testing.T) {
	now := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)
	got, err := parseNextStep("2026-12-15", now)
	if err != nil || got == nil || got.UTC().Hour() != 7 { // 10:00 МСК
		t.Fatalf("дата без времени: %v %v", got, err)
	}
	if got, err := parseNextStep("", now); got != nil || err != nil {
		t.Fatal("пустая строка снимает напоминание")
	}
	for _, bad := range []string{"завтра", "2020-01-01", "2030-01-01", "2026-12-15T25:00:00Z"} {
		if _, err := parseNextStep(bad, now); err == nil {
			t.Errorf("%q должна отклоняться", bad)
		}
	}
}

func TestCleanURLAndKind(t *testing.T) {
	for _, bad := range []string{"javascript:alert(1)", "ftp://x.ru", "http://", strings.Repeat("a", 600)} {
		if _, err := cleanURL(bad); err == nil {
			t.Errorf("%q должна отклоняться", bad)
		}
	}
	if u, err := cleanURL(" https://hh.ru/vacancy/1 "); err != nil || u != "https://hh.ru/vacancy/1" {
		t.Fatalf("ссылка: %q %v", u, err)
	}
	if !looksLikeInternship("Стажёр-аналитик") || !looksLikeInternship("Data Intern") || looksLikeInternship("Junior аналитик") {
		t.Fatal("распознавание стажировки по названию")
	}
}

func TestBoardSummary(t *testing.T) {
	b := &ApplicationBoard{ByStatus: map[string]int{"interview": 1, "applied": 1}, Applications: []ApplicationView{{Waiting: true}, {}}}
	got := boardSummary(b, 2, 1)
	for _, want := range []string{"2 отклика", "1 на этапе собеседования", "Ответили на 1 из 2", "1 отклик без ответа"} {
		if !strings.Contains(got, want) {
			t.Errorf("нет %q в %q", want, got)
		}
	}
	if !strings.Contains(boardSummary(&ApplicationBoard{ByStatus: map[string]int{}}, 0, 0), "Откликов пока нет") {
		t.Fatal("пустой трекер")
	}
}
