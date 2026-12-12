package service

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/pulse/career-assistant/internal/domain"
)

var stepKindRu = map[domain.StepKind]string{
	domain.StepCourse: "Курс", domain.StepEvent: "Мероприятие", domain.StepVacancy: "Вакансия", domain.StepAction: "Действие",
}

var stepStatusRu = map[string]string{"todo": "☐", "in_progress": "◐", "done": "☑", "skipped": "—"}

// ExportMarkdown — план развития в Markdown (для печати, отправки куратору, PDF-конвертации на фронте).
func (s *Service) ExportMarkdown(ctx context.Context, userID string, role domain.UserRole, id string) (string, error) {
	t, err := s.GetTrajectory(ctx, userID, role, id)
	if err != nil {
		return "", err
	}
	var b strings.Builder
	fmt.Fprintf(&b, "# %s\n\n", t.Title)
	fmt.Fprintf(&b, "**Роль:** %s  \n**Соответствие:** %d%%  \n**Прогресс:** %d%%\n\n", t.RoleTitle, int(t.MatchScore*100), int(t.Progress*100))
	fmt.Fprintf(&b, "%s\n\n## Почему эта траектория\n\n%s\n\n", t.Summary, t.Rationale)
	if len(t.Gaps) > 0 {
		b.WriteString("## Что прокачать\n\n| Навык | Сейчас | Нужно |\n|---|---|---|\n")
		for _, g := range t.Gaps {
			fmt.Fprintf(&b, "| %s | %.1f | %.0f |\n", g.Name, g.Current, g.Required)
		}
		b.WriteString("\n")
	}
	b.WriteString("## Шаги\n\n")
	for _, st := range t.Steps {
		fmt.Fprintf(&b, "%s **%d. %s: %s** _(недели %d–%d)_\n", stepStatusRu[st.Status], st.Order, stepKindRu[st.Kind], st.Title, st.WeekFrom, st.WeekTo)
		if st.Description != "" {
			fmt.Fprintf(&b, "   %s\n", st.Description)
		}
		if st.StartsAt != nil {
			fmt.Fprintf(&b, "   Дата: %s\n", st.StartsAt.Format("02.01.2006 15:04"))
		}
		if st.URL != "" {
			fmt.Fprintf(&b, "   Ссылка: %s\n", st.URL)
		}
		b.WriteString("\n")
	}
	return b.String(), nil
}

// ExportICS — календарь с мероприятиями и дедлайнами шагов траектории (импорт в Google/Яндекс/Outlook).
func (s *Service) ExportICS(ctx context.Context, userID string, role domain.UserRole, id string) (string, error) {
	t, err := s.GetTrajectory(ctx, userID, role, id)
	if err != nil {
		return "", err
	}
	esc := func(v string) string {
		r := strings.NewReplacer("\\", "\\\\", ";", "\\;", ",", "\\,", "\n", "\\n")
		return r.Replace(v)
	}
	base := t.CreatedAt
	var b strings.Builder
	b.WriteString("BEGIN:VCALENDAR\r\nVERSION:2.0\r\nPRODID:-//Pulse//Career Assistant//RU\r\nCALSCALE:GREGORIAN\r\n")
	stamp := time.Now().UTC().Format("20060102T150405Z")
	for _, st := range t.Steps {
		b.WriteString("BEGIN:VEVENT\r\n")
		fmt.Fprintf(&b, "UID:%s@pulse-career\r\nDTSTAMP:%s\r\n", st.ID, stamp)
		if st.StartsAt != nil && st.Kind == domain.StepEvent {
			start := st.StartsAt.UTC()
			fmt.Fprintf(&b, "DTSTART:%s\r\nDTEND:%s\r\n", start.Format("20060102T150405Z"), start.Add(90*time.Minute).Format("20060102T150405Z"))
		} else {
			// дедлайн шага — конец его последней недели, событие на весь день
			due := base.AddDate(0, 0, st.WeekTo*7)
			fmt.Fprintf(&b, "DTSTART;VALUE=DATE:%s\r\nDTEND;VALUE=DATE:%s\r\n", due.Format("20060102"), due.AddDate(0, 0, 1).Format("20060102"))
		}
		fmt.Fprintf(&b, "SUMMARY:%s\r\n", esc(stepKindRu[st.Kind]+": "+st.Title))
		desc := st.Description
		if st.URL != "" {
			desc += "\n" + st.URL
		}
		fmt.Fprintf(&b, "DESCRIPTION:%s\r\n", esc(desc))
		b.WriteString("END:VEVENT\r\n")
	}
	b.WriteString("END:VCALENDAR\r\n")
	return b.String(), nil
}
