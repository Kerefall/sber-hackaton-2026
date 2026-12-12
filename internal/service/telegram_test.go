package service

import (
	"strings"
	"testing"
	"time"

	"github.com/pulse/career-assistant/internal/telegram"
)

func TestFormatTelegram(t *testing.T) {
	msg := formatTelegram("Место <освободилось>", "Встреча & разбор")
	if msg != "<b>Место &lt;освободилось&gt;</b>\n\nВстреча &amp; разбор" {
		t.Fatalf("экранирование: %q", msg)
	}
	long := formatTelegram("План", strings.Repeat("& ", 5000))
	if n := len([]rune(long)); n > 4096 {
		t.Fatalf("сообщение длиннее лимита Telegram: %d", n)
	}
	if strings.HasSuffix(strings.TrimSuffix(long, "…"), "&amp") {
		t.Fatal("обрезка разорвала HTML-сущность")
	}
	if formatTelegram("Только заголовок", "  ") != "<b>Только заголовок</b>" {
		t.Fatal("пустое тело")
	}
}

func TestTelegramRetry(t *testing.T) {
	if d := telegramRetryIn(&telegram.APIError{Code: 429, RetryAfter: 9}, 1); d != 9*time.Second {
		t.Fatalf("429: %v", d)
	}
	if telegramRetryIn(&telegram.APIError{Code: 500}, 1) != 30*time.Second || telegramRetryIn(&telegram.APIError{Code: 500}, 3) != 270*time.Second {
		t.Fatal("нарастающая пауза между попытками")
	}
}
