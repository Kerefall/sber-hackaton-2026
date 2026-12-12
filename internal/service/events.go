package service

import (
	"context"
	"fmt"
	"time"

	"github.com/pulse/career-assistant/internal/domain"
	"github.com/pulse/career-assistant/internal/metrics"
)

// RegisterForEvent записывает студента на мероприятие (или в лист ожидания). Если мероприятие —
// шаг его траектории, шаг переходит в «в процессе».
func (s *Service) RegisterForEvent(ctx context.Context, userID, eventID string) (*domain.EventRegistration, error) {
	reg, err := s.store.RegisterForEvent(ctx, eventID, userID, time.Now())
	if err != nil {
		return nil, err
	}
	metrics.EventSignups.Inc(reg.Status)
	if reg.Status == "registered" {
		if _, err := s.store.SetEventStepStatus(ctx, userID, eventID, "in_progress"); err != nil {
			s.log.Warn("event step status", "err", err)
		}
	}
	return reg, nil
}

// CancelEventRegistration отменяет запись; освободившееся место получает первый из очереди
// вместе с уведомлением.
func (s *Service) CancelEventRegistration(ctx context.Context, userID, eventID string) error {
	promoted, err := s.store.CancelRegistration(ctx, eventID, userID, func(title string, at time.Time) domain.Notification {
		return domain.Notification{
			Kind: "event_seat", RefKind: "event", RefID: eventID,
			Title: "Освободилось место: " + title,
			Body:  fmt.Sprintf("Ты был(а) в листе ожидания — теперь ты в списке участников. Начало %s. Если планы поменялись, отмени запись, чтобы место досталось другому.", fmtWhen(at)),
		}
	})
	if err != nil {
		return err
	}
	metrics.EventSignups.Inc("cancelled")
	if _, err := s.store.SetEventStepStatus(ctx, userID, eventID, "todo"); err != nil {
		s.log.Warn("event step status", "err", err)
	}
	if promoted != nil {
		metrics.EventSignups.Inc("promoted")
		metrics.Notifications.Inc("event_seat")
		if _, err := s.store.SetEventStepStatus(ctx, promoted.UserID, eventID, "in_progress"); err != nil {
			s.log.Warn("event step status", "err", err)
		}
	}
	return nil
}

func (s *Service) EventAvailability(ctx context.Context, userID, eventID string) (*domain.EventAvailability, error) {
	ev, err := s.store.GetEvent(ctx, eventID)
	if err != nil {
		return nil, err
	}
	reg, wait, err := s.store.EventCounts(ctx, eventID)
	if err != nil {
		return nil, err
	}
	a := &domain.EventAvailability{Event: ev, Capacity: ev.Capacity, Registered: reg, Waitlist: wait, SeatsLeft: -1}
	if ev.Capacity > 0 {
		a.SeatsLeft = max(ev.Capacity-reg, 0)
	}
	if r, err := s.store.GetRegistration(ctx, eventID, userID); err == nil {
		a.MyStatus, a.MyPosition = r.Status, r.Position
	}
	return a, nil
}

func (s *Service) MyEvents(ctx context.Context, userID string) ([]domain.EventRegistration, error) {
	out, err := s.store.ListUserRegistrations(ctx, userID)
	return nonEmpty(out), err
}

func (s *Service) EventRegistrations(ctx context.Context, eventID string) ([]domain.EventRegistration, error) {
	if _, err := s.store.GetEvent(ctx, eventID); err != nil {
		return nil, err
	}
	out, err := s.store.ListEventRegistrations(ctx, eventID)
	return nonEmpty(out), err
}

// MarkAttendance — куратор отмечает, был ли студент. Посещение закрывает шаг траектории.
func (s *Service) MarkAttendance(ctx context.Context, eventID, userID string, attended bool) (*domain.EventRegistration, error) {
	reg, err := s.store.SetAttendance(ctx, eventID, userID, attended)
	if err != nil {
		return nil, err
	}
	status := "todo"
	if attended {
		status = "done"
	}
	if _, err := s.store.SetEventStepStatus(ctx, userID, eventID, status); err != nil {
		return nil, err
	}
	if attended {
		if ev, err := s.store.GetEvent(ctx, eventID); err == nil {
			s.addAutoPortfolio(ctx, eventItem(userID, ev))
		}
	}
	return reg, nil
}

var monthsGen = [...]string{"января", "февраля", "марта", "апреля", "мая", "июня", "июля", "августа", "сентября", "октября", "ноября", "декабря"}

// fmtWhen — «17 декабря в 18:00» по московскому времени (время платформы).
func fmtWhen(t time.Time) string {
	if loc, err := time.LoadLocation("Europe/Moscow"); err == nil {
		t = t.In(loc)
	}
	return fmt.Sprintf("%d %s в %s", t.Day(), monthsGen[t.Month()-1], t.Format("15:04"))
}
