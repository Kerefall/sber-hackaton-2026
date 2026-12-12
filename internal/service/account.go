package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"golang.org/x/crypto/bcrypt"

	"github.com/pulse/career-assistant/internal/domain"
	"github.com/pulse/career-assistant/internal/metrics"
)

// DataExport — всё, что платформа хранит о студенте (право на доступ к своим данным).
type DataExport struct {
	ExportedAt time.Time                  `json:"exported_at"`
	Note       string                     `json:"note"`
	Data       map[string]json.RawMessage `json:"data"`
}

func (s *Service) ExportMyData(ctx context.Context, userID string) (*DataExport, error) {
	data, err := s.store.ExportUserData(ctx, userID)
	if err != nil {
		return nil, err
	}
	if rs, err := s.store.AbilityResults(ctx, userID); err == nil && len(rs) > 0 {
		if b, err := json.Marshal(rs); err == nil {
			data["ability_results"] = b
		}
	}
	metrics.AccountActions.Inc("export")
	return &DataExport{ExportedAt: time.Now().UTC(), Data: data,
		Note: "Все данные, которые платформа хранит о тебе: профиль, беседы, траектории, записи, уведомления, портфолио. " +
			"Пароль хранится только в виде хеша и в выгрузку не входит."}, nil
}

// DeleteMyAccount удаляет учётную запись со всеми данными. Нужен пароль: удаление необратимо.
// Места на будущих мероприятиях освобождаются и достаются следующим в листе ожидания.
func (s *Service) DeleteMyAccount(ctx context.Context, userID, password string) error {
	u, err := s.store.UserByID(ctx, userID)
	if err != nil {
		return err
	}
	if u.Role == domain.RoleAdmin {
		return fmt.Errorf("%w: учётную запись администратора удаляет другой администратор", domain.ErrConflict)
	}
	if !s.loginLimiter.Allow(ctx, u.Email) { // та же защита от перебора, что и при входе
		return domain.ErrRateLimited
	}
	if password == "" || bcrypt.CompareHashAndPassword([]byte(u.PasswordHash), []byte(password)) != nil {
		return fmt.Errorf("%w: неверный пароль", domain.ErrValidation)
	}
	events, err := s.store.ActiveRegistrations(ctx, userID)
	if err != nil {
		return err
	}
	for _, ev := range events {
		if err := s.CancelEventRegistration(ctx, userID, ev); err != nil && !errors.Is(err, domain.ErrNotFound) && !errors.Is(err, domain.ErrConflict) {
			return err
		}
	}
	if err := s.store.DeleteUser(ctx, userID); err != nil {
		return err
	}
	s.activeUsers.Delete(userID)
	metrics.AccountActions.Inc("delete")
	s.log.Info("account deleted", "user_id", userID, "freed_events", len(events))
	return nil
}

const userCheckTTL = 30 * time.Second

// UserActive проверяет, что владелец токена ещё существует (токен удалённого аккаунта
// перестаёт работать). Результат кешируется на 30 с, чтобы не ходить в базу на каждый запрос.
func (s *Service) UserActive(ctx context.Context, userID string) error {
	if s.store == nil {
		return nil
	}
	if v, ok := s.activeUsers.Load(userID); ok && time.Since(v.(time.Time)) < userCheckTTL {
		return nil
	}
	ok, err := s.store.UserExists(ctx, userID)
	if err != nil {
		return err
	}
	if !ok {
		return domain.ErrUnauthorized
	}
	s.activeUsers.Store(userID, time.Now())
	return nil
}
