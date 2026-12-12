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

	"github.com/pulse/career-assistant/internal/domain"
	"github.com/pulse/career-assistant/internal/metrics"
	"github.com/pulse/career-assistant/internal/telegram"
)

// tgAPI — то, что сервису нужно от Telegram (в тестах подменяется).
type tgAPI interface {
	SendMessage(ctx context.Context, chatID int64, html string) error
	GetUpdates(ctx context.Context, offset int64, timeout int) ([]telegram.Update, error)
	DeleteWebhook(ctx context.Context) error
}

// SetTelegram подключает бота. bot — имя бота без @ (для ссылки привязки).
func (s *Service) SetTelegram(api tgAPI, bot string) {
	s.tg, s.tgBot = api, bot
}

const (
	telegramCodeTTL  = 15 * time.Minute
	telegramBatch    = 20
	telegramLease    = 2 * time.Minute
	telegramMaxRunes = 3900 // лимит Telegram — 4096 символов
)

// TelegramKinds — виды уведомлений, которые можно получать в Telegram.
var TelegramKinds = []struct {
	Kind  string `json:"kind"`
	Title string `json:"title"`
}{
	{"event_reminder", "Напоминания о мероприятиях"},
	{"event_seat", "Освободилось место на мероприятии"},
	{"step_overdue", "Отставание от плана"},
	{"new_vacancy", "Новые подходящие вакансии"},
	{"weekly_digest", "План на неделю"},
	{"stale_steps", "Устаревшие шаги в плане"},
	{"application_step", "Следующий шаг по отклику"},
	{"application_followup", "Отклик без ответа — пора уточнить"},
	{"broadcast", "Сообщения от кураторов"},
}

type TelegramStatus struct {
	Available bool      `json:"available"` // бот подключён на платформе
	Bot       string    `json:"bot,omitempty"`
	Linked    bool      `json:"linked"`
	Username  string    `json:"username,omitempty"`
	LinkedAt  time.Time `json:"linked_at,omitempty"`
	Kinds     []string  `json:"kinds"` // пусто — все виды
	AllKinds  any       `json:"all_kinds"`
}

func (s *Service) TelegramStatus(ctx context.Context, userID string) (*TelegramStatus, error) {
	st := &TelegramStatus{Available: s.tg != nil, Bot: s.tgBot, Kinds: []string{}, AllKinds: TelegramKinds}
	l, err := s.store.TelegramLinkByUser(ctx, userID)
	if errors.Is(err, domain.ErrNotFound) {
		return st, nil
	}
	if err != nil {
		return nil, err
	}
	st.Linked, st.Username, st.LinkedAt = true, l.Username, l.LinkedAt
	if l.Kinds != nil {
		st.Kinds = l.Kinds
	}
	return st, nil
}

type TelegramLinkCode struct {
	DeepLink  string    `json:"deep_link"` // https://t.me/<бот>?start=<код>
	Code      string    `json:"code"`      // если ссылка не открывается: отправить боту /start <код>
	ExpiresAt time.Time `json:"expires_at"`
}

// TelegramLinkCode выдаёт одноразовую ссылку привязки. В базе хранится только хеш кода.
func (s *Service) TelegramLinkCode(ctx context.Context, userID string) (*TelegramLinkCode, error) {
	if s.tg == nil {
		return nil, fmt.Errorf("%w: Telegram-бот на платформе не подключён", domain.ErrValidation)
	}
	buf := make([]byte, 18)
	if _, err := rand.Read(buf); err != nil {
		return nil, err
	}
	code := base64.RawURLEncoding.EncodeToString(buf) // символы, допустимые в параметре start
	exp, err := s.store.SaveTelegramCode(ctx, userID, hashCode(code), telegramCodeTTL)
	if err != nil {
		return nil, err
	}
	return &TelegramLinkCode{DeepLink: "https://t.me/" + s.tgBot + "?start=" + code, Code: code, ExpiresAt: exp}, nil
}

func hashCode(code string) string {
	h := sha256.Sum256([]byte("tg-link\x00" + code))
	return hex.EncodeToString(h[:])
}

func (s *Service) SetTelegramKinds(ctx context.Context, userID string, kinds []string) (*TelegramStatus, error) {
	known := map[string]bool{}
	for _, k := range TelegramKinds {
		known[k.Kind] = true
	}
	clean := []string{}
	for _, k := range kinds {
		if !known[k] {
			return nil, fmt.Errorf("%w: неизвестный вид уведомлений %q", domain.ErrValidation, k)
		}
		if !contains(clean, k) {
			clean = append(clean, k)
		}
	}
	if len(kinds) > 0 && len(clean) == 0 {
		return nil, fmt.Errorf("%w: выбери хотя бы один вид или отключи Telegram", domain.ErrValidation)
	}
	if err := s.store.SetTelegramKinds(ctx, userID, clean); err != nil {
		if errors.Is(err, domain.ErrNotFound) {
			return nil, fmt.Errorf("%w: Telegram ещё не привязан", domain.ErrConflict)
		}
		return nil, err
	}
	return s.TelegramStatus(ctx, userID)
}

func (s *Service) UnlinkTelegram(ctx context.Context, userID string) error {
	ok, err := s.store.DeleteTelegramLink(ctx, userID)
	if err != nil {
		return err
	}
	if !ok {
		return domain.ErrNotFound
	}
	return nil
}

// ---------- бот ----------

const tgHelp = "Я присылаю уведомления платформы «Пульс»: напоминания о мероприятиях, освободившиеся места, " +
	"новые подходящие вакансии и план на неделю.\n\n" +
	"/digest — план на эту неделю\n/stop — отключить уведомления\n\n" +
	"Привязать аккаунт можно в профиле на платформе: раздел «Уведомления» → «Подключить Telegram»."

// HandleTelegramUpdate обрабатывает сообщение боту: привязка по коду, /stop, /digest, /help.
// Отвечает только в личных чатах.
func (s *Service) HandleTelegramUpdate(ctx context.Context, up telegram.Update) {
	m := up.Message
	if s.tg == nil || m == nil || m.Chat.Type != "private" {
		return
	}
	reply := s.botReply(ctx, m)
	if reply == "" {
		return
	}
	if err := s.tg.SendMessage(ctx, m.Chat.ID, reply); err != nil {
		s.log.Warn("telegram reply failed", "err", err)
	}
}

func (s *Service) botReply(ctx context.Context, m *telegram.Message) string {
	text := strings.TrimSpace(m.Text)
	cmd, arg, _ := strings.Cut(text, " ")
	cmd = strings.ToLower(strings.TrimSuffix(cmd, "@"+s.tgBot)) // /start@bot в некоторых клиентах
	arg = strings.TrimSpace(arg)
	username := ""
	if m.From != nil {
		username = m.From.Username
	}
	switch cmd {
	case "/start":
		if arg != "" {
			userID, err := s.store.ConsumeTelegramCode(ctx, hashCode(arg), m.Chat.ID, username)
			if errors.Is(err, domain.ErrNotFound) {
				metrics.TelegramLinks.Inc("expired")
				return "Ссылка устарела или уже использована. Получи новую в профиле на платформе — она действует 15 минут."
			}
			if err != nil {
				s.log.Warn("telegram link failed", "err", err)
				return "Не получилось привязать аккаунт, попробуй ещё раз чуть позже."
			}
			metrics.TelegramLinks.Inc("linked")
			name := ""
			if u, err := s.store.UserByID(ctx, userID); err == nil && u.FullName != "" {
				name = ", " + telegram.Escape(strings.Fields(u.FullName)[0])
			}
			return "Готово" + name + "! Теперь уведомления платформы «Пульс» будут приходить сюда.\n\n" +
				"/digest — план на эту неделю\n/stop — отключить"
		}
		if _, err := s.store.TelegramLinkByChat(ctx, m.Chat.ID); err == nil {
			return "Уведомления уже приходят в этот чат.\n\n/digest — план на неделю\n/stop — отключить"
		}
		return tgHelp
	case "/stop":
		if ok, err := s.store.DeleteTelegramLinkByChat(ctx, m.Chat.ID); err == nil && ok {
			metrics.TelegramLinks.Inc("unlinked")
			return "Уведомления отключены. Включить снова можно в профиле на платформе."
		}
		return "Этот чат не привязан к аккаунту «Пульса»."
	case "/digest":
		l, err := s.store.TelegramLinkByChat(ctx, m.Chat.ID)
		if err != nil {
			return "Сначала привяжи аккаунт: профиль на платформе → «Уведомления» → «Подключить Telegram»."
		}
		d, err := s.Digest(ctx, l.UserID, time.Now())
		if err != nil {
			s.log.Warn("telegram digest failed", "err", err)
			return "Не получилось собрать план, попробуй позже."
		}
		return "<b>План на неделю</b>\n\n" + telegram.Escape(truncate(d.Text, telegramMaxRunes))
	default:
		return tgHelp
	}
}

// ---------- отправка ----------

// RunTelegram — фоновая доставка: отправка очереди уведомлений (на каждом экземпляре — очередь общая,
// SKIP LOCKED не даёт отправить дважды) и, если не включён вебхук, длинный опрос бота (только на одном
// экземпляре: его выбирает блокировка в PostgreSQL).
func (s *Service) RunTelegram(ctx context.Context, sendEvery time.Duration, poll bool) {
	if s.tg == nil {
		return
	}
	if poll {
		go s.pollTelegram(ctx)
	}
	t := time.NewTicker(sendEvery)
	defer t.Stop()
	for {
		if _, err := s.SendTelegramBatch(ctx); err != nil && ctx.Err() == nil {
			s.log.Warn("telegram send batch failed", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// SendTelegramBatch отправляет порцию очереди. Возвращает число доставленных сообщений.
func (s *Service) SendTelegramBatch(ctx context.Context) (int, error) {
	items, err := s.store.ClaimTelegramOutbox(ctx, telegramBatch, telegramLease)
	if err != nil {
		return 0, err
	}
	sent := 0
	for i, it := range items {
		if i > 0 {
			time.Sleep(40 * time.Millisecond) // общий лимит Telegram — около 30 сообщений в секунду
		}
		err := s.tg.SendMessage(ctx, it.ChatID, formatTelegram(it.Title, it.Body))
		switch {
		case err == nil:
			sent++
			metrics.TelegramMessages.Inc("sent")
			if err := s.store.MarkTelegramSent(ctx, it.ID); err != nil {
				s.log.Warn("telegram mark sent", "err", err)
			}
		case telegram.Blocked(err):
			// студент заблокировал бота: отвязываем, чтобы не стучаться впустую
			metrics.TelegramMessages.Inc("blocked")
			_, _ = s.store.DeleteTelegramLinkByChat(ctx, it.ChatID)
			_ = s.store.MarkTelegramFailed(ctx, it.ID, "blocked", 24*time.Hour)
		default:
			metrics.TelegramMessages.Inc("failed")
			_ = s.store.MarkTelegramFailed(ctx, it.ID, truncate(err.Error(), 200), telegramRetryIn(err, it.Attempts))
		}
		if ctx.Err() != nil {
			return sent, ctx.Err()
		}
	}
	return sent, nil
}

// telegramRetryIn — когда повторить: по указанию Telegram при 429, иначе 30 с, 2 мин, 4.5 мин, 8 мин.
func telegramRetryIn(err error, attempt int) time.Duration {
	var ae *telegram.APIError
	if errors.As(err, &ae) && ae.RetryAfter > 0 {
		return time.Duration(ae.RetryAfter) * time.Second
	}
	return time.Duration(attempt*attempt) * 30 * time.Second
}

func formatTelegram(title, body string) string {
	msg := "<b>" + telegram.Escape(truncate(title, 200)) + "</b>"
	if strings.TrimSpace(body) == "" {
		return msg
	}
	// экранируем по символу и следим за длиной уже экранированного текста: «&» превращается в «&amp;»,
	// а обрезать посреди сущности нельзя
	var b strings.Builder
	budget := telegramMaxRunes - len([]rune(msg)) - 3
	used := 0
	for _, r := range body {
		e := telegram.Escape(string(r))
		n := len([]rune(e))
		if used+n > budget {
			b.WriteString("…")
			break
		}
		b.WriteString(e)
		used += n
	}
	return msg + "\n\n" + b.String()
}

func (s *Service) pollTelegram(ctx context.Context) {
	for ctx.Err() == nil {
		release, ok, err := s.store.TryAdvisoryLock(ctx, "telegram-poll")
		if err != nil || !ok {
			// опрашивает другой экземпляр (или база недоступна) — проверим позже
			select {
			case <-ctx.Done():
				return
			case <-time.After(30 * time.Second):
			}
			continue
		}
		s.log.Info("telegram: polling updates on this instance")
		s.pollLoop(ctx)
		release()
	}
}

func (s *Service) pollLoop(ctx context.Context) {
	if err := s.tg.DeleteWebhook(ctx); err != nil {
		s.log.Warn("telegram deleteWebhook failed", "err", err)
	}
	var offset int64
	for ctx.Err() == nil {
		ups, err := s.tg.GetUpdates(ctx, offset, 25)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			s.log.Warn("telegram getUpdates failed", "err", err)
			select {
			case <-ctx.Done():
				return
			case <-time.After(5 * time.Second):
			}
			continue
		}
		for _, up := range ups {
			if up.UpdateID >= offset {
				offset = up.UpdateID + 1
			}
			s.HandleTelegramUpdate(ctx, up)
		}
	}
}
