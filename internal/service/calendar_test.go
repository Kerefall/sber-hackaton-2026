package service

import (
	"strings"
	"testing"
	"time"

	"github.com/pulse/career-assistant/internal/domain"
	"github.com/pulse/career-assistant/internal/storage"
)

func TestBuildCalendar(t *testing.T) {
	at := time.Date(2026, 12, 15, 15, 0, 0, 0, time.FixedZone("MSK", 3*3600))
	ev := domain.Event{ID: "e1", Title: "SQL, оконные функции; разбор", ExpertName: "Анна", ExpertPosition: "аналитик",
		Description: strings.Repeat("Длинное описание с кириллицей. ", 10), StartsAt: at, DurationMin: 90, Format: "online", URL: "https://pulse.example/e1"}
	out := string(buildCalendar([]storage.CalendarEvent{{Event: ev, Status: "registered"}, {Event: domain.Event{ID: "e2", Title: "Хакатон", StartsAt: at}, Status: "waitlisted"}}, at))

	for _, want := range []string{
		"BEGIN:VCALENDAR\r\n", "END:VCALENDAR\r\n", "DTSTART:20261215T120000Z", "DTEND:20261215T133000Z",
		`SUMMARY:SQL\, оконные функции\; разбор`, "LOCATION:Онлайн", "UID:e1@pulse-career", "TRIGGER:-PT1H",
		"SUMMARY:[лист ожидания] Хакатон", "STATUS:TENTATIVE", "DTEND:20261215T130000Z", // без длительности — час
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("нет %q в\n%s", want, out)
		}
	}
	for _, l := range strings.Split(out, "\r\n") {
		if len(l) > 75 {
			t.Fatalf("строка длиннее 75 байт: %q", l)
		}
		if !strings.HasPrefix(l, " ") && l != "" && !strings.Contains(l, ":") {
			t.Fatalf("битая строка: %q", l)
		}
	}
	// перенос строк не разрывает символы
	unfolded := strings.ReplaceAll(out, "\r\n ", "")
	if !strings.Contains(unfolded, strings.Repeat("Длинное описание с кириллицей. ", 10)[:100]) {
		t.Fatal("после склейки строк описание должно восстановиться")
	}
	if strings.Contains(out, "\n\n") || strings.Count(out, "\n") != strings.Count(out, "\r\n") {
		t.Fatal("переводы строк в ICS — только CRLF")
	}
}
