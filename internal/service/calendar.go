package service

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/pulse/career-assistant/internal/domain"
	"github.com/pulse/career-assistant/internal/storage"
)

// ---------- iCalendar (RFC 5545) ----------

const icsProdID = "-//Pulse//Career Assistant//RU"

// EventICS — одно мероприятие файлом .ics (кнопка «Добавить в календарь»).
func (s *Service) EventICS(ctx context.Context, eventID string) ([]byte, string, error) {
	ev, err := s.store.GetEvent(ctx, eventID)
	if err != nil {
		return nil, "", err
	}
	var b icsBuilder
	b.begin("Пульс: " + ev.Title)
	b.event(*ev, "", time.Now())
	return b.end(), "pulse-event-" + ev.ID + ".ics", nil
}

// MyCalendarICS — все записи студента одним календарём.
func (s *Service) MyCalendarICS(ctx context.Context, userID string) ([]byte, error) {
	items, err := s.store.ListUserCalendar(ctx, userID)
	if err != nil {
		return nil, err
	}
	return buildCalendar(items, time.Now()), nil
}

func buildCalendar(items []storage.CalendarEvent, now time.Time) []byte {
	var b icsBuilder
	b.begin("Пульс: мои мероприятия")
	for _, it := range items {
		b.event(it.Event, it.Status, now)
	}
	return b.end()
}

type icsBuilder struct{ sb strings.Builder }

func (b *icsBuilder) line(name, value string) {
	// длинные строки переносятся по 75 байт, не разрывая символы UTF-8
	l := name + ":" + value
	first := true
	for len(l) > 0 {
		limit := 75
		if !first {
			limit = 74
			b.sb.WriteString(" ")
		}
		n := len(l)
		if n > limit {
			n = limit
			for n > 0 && !utf8.RuneStart(l[n]) {
				n--
			}
		}
		b.sb.WriteString(l[:n] + "\r\n")
		l = l[n:]
		first = false
	}
}

func (b *icsBuilder) begin(name string) {
	b.line("BEGIN", "VCALENDAR")
	b.line("VERSION", "2.0")
	b.line("PRODID", icsProdID)
	b.line("CALSCALE", "GREGORIAN")
	b.line("METHOD", "PUBLISH")
	b.line("X-WR-CALNAME", icsText(name))
	b.line("X-PUBLISHED-TTL", "PT1H") // как часто календарю перечитывать подписку
}

func (b *icsBuilder) end() []byte {
	b.line("END", "VCALENDAR")
	return []byte(b.sb.String())
}

func (b *icsBuilder) event(ev domain.Event, status string, now time.Time) {
	dur := ev.DurationMin
	if dur <= 0 {
		dur = 60
	}
	title := ev.Title
	switch status {
	case "waitlisted":
		title = "[лист ожидания] " + title
	}
	var desc []string
	if ev.ExpertName != "" {
		e := "Эксперт: " + ev.ExpertName
		if ev.ExpertPosition != "" {
			e += ", " + ev.ExpertPosition
		}
		desc = append(desc, e)
	}
	if ev.Description != "" {
		desc = append(desc, ev.Description)
	}
	if status == "waitlisted" {
		desc = append(desc, "Ты в листе ожидания: если место освободится, придёт уведомление.")
	}
	location := ev.Location
	if location == "" && ev.Format == "online" {
		location = "Онлайн"
	}
	b.line("BEGIN", "VEVENT")
	b.line("UID", ev.ID+"@pulse-career")
	b.line("DTSTAMP", icsTime(now))
	b.line("DTSTART", icsTime(ev.StartsAt))
	b.line("DTEND", icsTime(ev.StartsAt.Add(time.Duration(dur)*time.Minute)))
	b.line("SUMMARY", icsText(title))
	if len(desc) > 0 {
		b.line("DESCRIPTION", icsText(strings.Join(desc, "\n\n")))
	}
	if location != "" {
		b.line("LOCATION", icsText(location))
	}
	if u := ev.URL; u != "" && !strings.ContainsFunc(u, unicode.IsControl) && (strings.HasPrefix(u, "https://") || strings.HasPrefix(u, "http://")) {
		b.line("URL", u)
	}
	if status == "waitlisted" {
		b.line("STATUS", "TENTATIVE")
	} else {
		b.line("STATUS", "CONFIRMED")
	}
	b.line("BEGIN", "VALARM") // напоминание за час
	b.line("TRIGGER", "-PT1H")
	b.line("ACTION", "DISPLAY")
	b.line("DESCRIPTION", icsText(ev.Title))
	b.line("END", "VALARM")
	b.line("END", "VEVENT")
}

func icsTime(t time.Time) string { return t.UTC().Format("20060102T150405Z") }

var icsEscaper = strings.NewReplacer(`\`, `\\`, ";", `\;`, ",", `\,`, "\r\n", `\n`, "\n", `\n`, "\r", `\n`)

func icsText(s string) string { return icsEscaper.Replace(s) }

// ---------- ссылка-подписка ----------

type CalendarFeed struct {
	URL       string    `json:"url,omitempty"` // только при создании: секрет больше нигде не показывается
	Enabled   bool      `json:"enabled"`
	CreatedAt time.Time `json:"created_at,omitempty"`
	Hint      string    `json:"hint"`
}

const calendarHint = "Добавь ссылку в календарь как подписку («Добавить календарь по URL» в Google Календаре, «Подписка на календарь» на iPhone) — записи на мероприятия будут появляться там сами. Ссылка личная: не публикуй её. Если она утекла — создай новую, старая перестанет работать."

func calendarHash(token string) string {
	h := sha256.Sum256([]byte("calendar\x00" + token))
	return hex.EncodeToString(h[:])
}

// CreateCalendarFeed выдаёт новую ссылку-подписку; прежняя перестаёт работать.
func (s *Service) CreateCalendarFeed(ctx context.Context, userID, baseURL string) (*CalendarFeed, error) {
	buf := make([]byte, 24)
	if _, err := rand.Read(buf); err != nil {
		return nil, err
	}
	token := base64.RawURLEncoding.EncodeToString(buf)
	if err := s.store.SetCalendarFeed(ctx, userID, calendarHash(token)); err != nil {
		return nil, err
	}
	return &CalendarFeed{URL: strings.TrimRight(baseURL, "/") + "/api/v1/calendar/" + token + ".ics",
		Enabled: true, CreatedAt: time.Now().UTC(), Hint: calendarHint}, nil
}

func (s *Service) CalendarFeedStatus(ctx context.Context, userID string) (*CalendarFeed, error) {
	at, err := s.store.CalendarFeedCreated(ctx, userID)
	if errors.Is(err, domain.ErrNotFound) {
		return &CalendarFeed{Hint: calendarHint}, nil
	}
	if err != nil {
		return nil, err
	}
	return &CalendarFeed{Enabled: true, CreatedAt: at, Hint: calendarHint}, nil
}

func (s *Service) DeleteCalendarFeed(ctx context.Context, userID string) error {
	ok, err := s.store.DeleteCalendarFeed(ctx, userID)
	if err != nil {
		return err
	}
	if !ok {
		return domain.ErrNotFound
	}
	return nil
}

// CalendarByToken — календарь по секретной ссылке (без входа).
func (s *Service) CalendarByToken(ctx context.Context, token string) ([]byte, error) {
	if len(token) < 20 || len(token) > 64 {
		return nil, domain.ErrNotFound
	}
	userID, err := s.store.CalendarFeedUser(ctx, calendarHash(token))
	if err != nil {
		return nil, err
	}
	data, err := s.MyCalendarICS(ctx, userID)
	if err != nil {
		return nil, fmt.Errorf("calendar feed: %w", err)
	}
	return data, nil
}
