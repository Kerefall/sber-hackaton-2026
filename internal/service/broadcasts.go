package service

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/pulse/career-assistant/internal/domain"
	"github.com/pulse/career-assistant/internal/storage"
)

// Рассылки по сегментам: куратор выбирает студентов по условиям, смотрит предпросмотр (сколько и кто),
// затем отправляет, подтверждая число получателей. Сообщение приходит как уведомление и в Telegram.

const (
	maxBroadcastRecipients = 20000
	maxBroadcastsPerDay    = 10 // на одного сотрудника: защита от случайных повторов
)

// BroadcastSegmentInput — условия сегмента; all=true — все студенты (условия тогда не нужны).
type BroadcastSegmentInput struct {
	storage.Segment
	All bool `json:"all"`
}

type BroadcastPreview struct {
	Count       int                     `json:"count"`
	Sample      []storage.SegmentMember `json:"sample"` // первые 20 по алфавиту
	Description string                  `json:"description"`
}

type BroadcastInput struct {
	Segment       BroadcastSegmentInput `json:"segment"`
	Title         string                `json:"title"`
	Body          string                `json:"body"`
	ExpectedCount *int                  `json:"expected_count"` // число из предпросмотра: защита от отправки не тем
}

func (s *Service) validateSegment(ctx context.Context, in BroadcastSegmentInput) error {
	seg := in.Segment
	empty := seg.RoleID == "" && seg.HasActivePlan == nil && seg.InactiveDays == 0 && seg.ActiveWithin == 0 &&
		len(seg.CourseYears) == 0 && seg.City == "" && seg.University == "" && len(seg.Interests) == 0 &&
		seg.RegisteredFrom == "" && seg.RegisteredTo == "" && seg.Outcome == "" && len(seg.RiskLevels) == 0 && len(seg.StudentIDs) == 0
	bad := func(msg string) error { return fmt.Errorf("%w: %s", domain.ErrValidation, msg) }
	switch {
	case empty && !in.All:
		return bad("задайте хотя бы одно условие сегмента или all=true — рассылка всем студентам")
	case !empty && in.All:
		return bad("all=true нельзя сочетать с условиями")
	}
	if seg.RoleID != "" {
		cat, err := s.Catalog(ctx)
		if err != nil {
			return err
		}
		if cat.Role(seg.RoleID) == nil {
			return fmt.Errorf("%w: роль %q не найдена", domain.ErrNotFound, seg.RoleID)
		}
	}
	if seg.InactiveDays < 0 || seg.InactiveDays > 365 || seg.ActiveWithin < 0 || seg.ActiveWithin > 365 {
		return bad("inactive_days и active_within — от 1 до 365")
	}
	for _, y := range seg.CourseYears {
		if y < 1 || y > 6 {
			return bad("course_years — курсы от 1 до 6")
		}
	}
	if utf8.RuneCountInString(seg.City) > 100 || utf8.RuneCountInString(seg.University) > 200 || len(seg.Interests) > 20 {
		return bad("слишком длинные условия: город до 100 символов, вуз до 200, интересов до 20")
	}
	for _, d := range []string{seg.RegisteredFrom, seg.RegisteredTo} {
		if d != "" {
			if _, err := time.Parse("2006-01-02", d); err != nil {
				return bad("registered_from и registered_to — даты ГГГГ-ММ-ДД")
			}
		}
	}
	if seg.Outcome != "" && seg.Outcome != "none" && seg.Outcome != "any" {
		return bad("outcome — none или any")
	}
	for _, l := range seg.RiskLevels {
		if levelRank[l] == 0 {
			return bad("risk_levels — high, medium, low")
		}
	}
	if len(seg.StudentIDs) > 1000 {
		return bad("student_ids — до 1000 студентов")
	}
	for _, id := range seg.StudentIDs {
		if !isUUID(id) {
			return bad("student_ids — идентификаторы студентов")
		}
	}
	return nil
}

func (s *Service) segmentMembers(ctx context.Context, in BroadcastSegmentInput) ([]storage.SegmentMember, error) {
	if err := s.validateSegment(ctx, in); err != nil {
		return nil, err
	}
	seg := in.Segment
	if len(seg.RiskLevels) > 0 {
		// риск считает сервис, поэтому сначала берём студентов нужного уровня и сужаем ими SQL-выборку:
		// фильтр после LIMIT отрезал бы студентов в конце алфавита
		rep, err := s.RiskReport(ctx, "", true)
		if err != nil {
			return nil, err
		}
		want := map[string]bool{}
		for _, l := range seg.RiskLevels {
			want[l] = true
		}
		listed := map[string]bool{}
		for _, id := range seg.StudentIDs {
			listed[id] = true
		}
		ids := []string{}
		for _, r := range rep.Students {
			if want[r.Level] && (len(seg.StudentIDs) == 0 || listed[r.UserID]) {
				ids = append(ids, r.UserID)
			}
		}
		if len(ids) == 0 {
			return []storage.SegmentMember{}, nil
		}
		seg.StudentIDs = ids
	}
	return s.store.SegmentStudents(ctx, seg, maxBroadcastRecipients+1)
}

func (s *Service) PreviewBroadcast(ctx context.Context, in BroadcastSegmentInput) (*BroadcastPreview, error) {
	members, err := s.segmentMembers(ctx, in)
	if err != nil {
		return nil, err
	}
	p := &BroadcastPreview{Count: len(members), Sample: members, Description: s.segmentDescription(ctx, in)}
	if len(p.Sample) > 20 {
		p.Sample = p.Sample[:20]
	}
	return p, nil
}

func (s *Service) SendBroadcast(ctx context.Context, a Actor, in BroadcastInput) (*storage.Broadcast, error) {
	title, body := strings.TrimSpace(in.Title), strings.TrimSpace(in.Body)
	if title == "" || utf8.RuneCountInString(title) > 120 {
		return nil, fmt.Errorf("%w: заголовок — от 1 до 120 символов", domain.ErrValidation)
	}
	if body == "" || utf8.RuneCountInString(body) > 2000 {
		return nil, fmt.Errorf("%w: текст — от 1 до 2000 символов", domain.ErrValidation)
	}
	if in.ExpectedCount == nil {
		return nil, fmt.Errorf("%w: expected_count — число получателей из предпросмотра", domain.ErrValidation)
	}
	if !s.allowWrite(ctx, a.ID) {
		return nil, domain.ErrRateLimited
	}
	var b *storage.Broadcast
	// проверка лимита и отправка — под блокировкой автора, чтобы двойной клик не обошёл лимит
	err := s.store.WithAdvisoryLock(ctx, "broadcast:"+a.ID, func() error {
		var err error
		b, err = s.sendBroadcastLocked(ctx, a, in, title, body)
		return err
	})
	if err != nil {
		return nil, err
	}
	s.log.Info("broadcast sent", "id", b.ID, "author", a.ID, "recipients", b.Recipients)
	return b, nil
}

func (s *Service) sendBroadcastLocked(ctx context.Context, a Actor, in BroadcastInput, title, body string) (*storage.Broadcast, error) {
	if n, err := s.store.BroadcastsSince(ctx, a.ID, time.Now().Add(-24*time.Hour)); err != nil {
		return nil, err
	} else if n >= maxBroadcastsPerDay {
		return nil, fmt.Errorf("%w: за сутки отправлено уже %d рассылок — это лимит", domain.ErrRateLimited, maxBroadcastsPerDay)
	}
	members, err := s.segmentMembers(ctx, in.Segment)
	if err != nil {
		return nil, err
	}
	switch {
	case len(members) == 0:
		return nil, fmt.Errorf("%w: в сегменте нет студентов", domain.ErrValidation)
	case len(members) > maxBroadcastRecipients:
		return nil, fmt.Errorf("%w: больше %d получателей — сузьте сегмент", domain.ErrValidation, maxBroadcastRecipients)
	case len(members) != *in.ExpectedCount:
		return nil, fmt.Errorf("%w: состав сегмента изменился — сейчас %d %s, а в предпросмотре было %d; проверьте ещё раз",
			domain.ErrConflict, len(members), plural(len(members), "получатель", "получателя", "получателей"), *in.ExpectedCount)
	}
	seg, _ := json.Marshal(in.Segment)
	ids := make([]string, len(members))
	for i, m := range members {
		ids[i] = m.ID
	}
	b := &storage.Broadcast{AuthorID: a.ID, Title: title, Body: body, Segment: seg}
	if err := s.store.SendBroadcast(ctx, b, ids); err != nil {
		return nil, err
	}
	return b, nil
}

func (s *Service) ListBroadcasts(ctx context.Context) ([]storage.Broadcast, error) {
	return s.store.ListBroadcasts(ctx, 50)
}

// segmentDescription — сегмент человеческими словами, чтобы куратор видел, кому пишет.
func (s *Service) segmentDescription(ctx context.Context, in BroadcastSegmentInput) string {
	if in.All {
		return "Все студенты."
	}
	seg := in.Segment
	var parts []string
	if seg.RoleID != "" {
		title := seg.RoleID
		if cat, err := s.Catalog(ctx); err == nil && cat.Role(seg.RoleID) != nil {
			title = cat.Role(seg.RoleID).Title
		}
		parts = append(parts, "с активным планом к роли «"+title+"»")
	}
	if seg.HasActivePlan != nil {
		if *seg.HasActivePlan {
			parts = append(parts, "с активным планом")
		} else {
			parts = append(parts, "без активного плана")
		}
	}
	if seg.InactiveDays > 0 {
		parts = append(parts, fmt.Sprintf("не появлялись %d+ %s", seg.InactiveDays, plural(seg.InactiveDays, "день", "дня", "дней")))
	}
	if seg.ActiveWithin > 0 {
		parts = append(parts, fmt.Sprintf("были активны за %d %s", seg.ActiveWithin, plural(seg.ActiveWithin, "день", "дня", "дней")))
	}
	if len(seg.CourseYears) > 0 {
		ys := make([]string, len(seg.CourseYears))
		for i, y := range seg.CourseYears {
			ys[i] = fmt.Sprint(y)
		}
		parts = append(parts, "курс: "+strings.Join(ys, ", "))
	}
	if seg.City != "" {
		parts = append(parts, "город: "+seg.City)
	}
	if seg.University != "" {
		parts = append(parts, "вуз: "+seg.University)
	}
	if len(seg.Interests) > 0 {
		parts = append(parts, "интересы: "+strings.Join(seg.Interests, ", "))
	}
	if seg.RegisteredFrom != "" || seg.RegisteredTo != "" {
		parts = append(parts, strings.TrimSpace("зарегистрировались "+
			map[bool]string{true: "с " + seg.RegisteredFrom + " ", false: ""}[seg.RegisteredFrom != ""]+
			map[bool]string{true: "по " + seg.RegisteredTo, false: ""}[seg.RegisteredTo != ""]))
	}
	switch seg.Outcome {
	case "none":
		parts = append(parts, "ещё без стажировки, оффера или работы")
	case "any":
		parts = append(parts, "уже со стажировкой, оффером или работой")
	}
	if len(seg.RiskLevels) > 0 {
		parts = append(parts, "уровень риска: "+strings.Join(seg.RiskLevels, ", "))
	}
	if len(seg.StudentIDs) > 0 {
		parts = append(parts, fmt.Sprintf("из списка (%d)", len(seg.StudentIDs)))
	}
	return "Студенты " + strings.Join(parts, "; ") + "."
}
