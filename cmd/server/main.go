// Command server — backend LLM-ассистента построения карьерной траектории «Пульс для студентов».
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/pulse/career-assistant/internal/config"
	"github.com/pulse/career-assistant/internal/httpapi"
	"github.com/pulse/career-assistant/internal/llm"
	"github.com/pulse/career-assistant/internal/metrics"
	"github.com/pulse/career-assistant/internal/seed"
	"github.com/pulse/career-assistant/internal/semantic"
	"github.com/pulse/career-assistant/internal/service"
	"github.com/pulse/career-assistant/internal/storage"
	"github.com/pulse/career-assistant/internal/telegram"
)

func main() {
	log := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo}))
	slog.SetDefault(log)
	if err := run(log); err != nil {
		log.Error("fatal", "err", err)
		os.Exit(1)
	}
}

// setupSemantic создаёт движок семантического поиска: эмбеддер из конфигурации,
// векторы в pgvector (или в памяти, если расширение недоступно).
func setupSemantic(ctx context.Context, cfg config.Config, store *storage.Store, log *slog.Logger) *semantic.Engine {
	ec := cfg.Embeddings
	emb, err := semantic.NewEmbedder(semantic.Config{Provider: ec.Provider, Model: ec.Model, BaseURL: ec.BaseURL, APIKey: ec.APIKey,
		Dim: ec.Dim, QueryPrefix: ec.QueryPrefix, DocPrefix: ec.DocPrefix, Timeout: ec.Timeout})
	if errors.Is(err, semantic.ErrDisabled) {
		log.Info("semantic search disabled")
		return nil
	}
	if err != nil {
		log.Error("semantic search disabled: bad embeddings config", "err", err)
		return nil
	}
	var vs semantic.VectorStore
	if pg, err := store.EnableVectors(ctx); err == nil {
		vs = pg
	} else {
		log.Warn("pgvector unavailable, using in-memory vector index", "err", err)
		vs = semantic.NewMemory()
	}
	log.Info("semantic search enabled", "model", emb.Model(), "backend", vs.Backend())
	return semantic.NewEngine(emb, vs, ec.MinScore, log)
}

// setupTelegram подключает бота, если задан TELEGRAM_BOT_TOKEN. Ошибка Telegram не мешает запуску:
// уведомления остаются в приложении, доставка в Telegram просто выключена.
func setupTelegram(ctx context.Context, tc config.TelegramConfig, svc *service.Service, log *slog.Logger) {
	if tc.BotToken == "" {
		return
	}
	client := telegram.New(tc.APIURL, tc.BotToken)
	cctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	me, err := client.GetMe(cctx)
	if err != nil {
		log.Warn("telegram disabled: bot check failed", "err", err) // токен в текст ошибки не попадает
		return
	}
	poll := tc.WebhookURL == ""
	if !poll {
		if err := client.SetWebhook(cctx, tc.WebhookURL, tc.WebhookSecret); err != nil {
			log.Warn("telegram: setWebhook failed, falling back to polling", "err", err)
			poll = true
		}
	}
	svc.SetTelegram(client, me.Username)
	log.Info("telegram enabled", "bot", me.Username, "updates", map[bool]string{true: "polling", false: "webhook"}[poll])
	go svc.RunTelegram(ctx, tc.SendInterval, poll)
}

func run(log *slog.Logger) error {
	cfg := config.Load()
	if problems := cfg.Problems(); len(problems) > 0 {
		if cfg.Production {
			return fmt.Errorf("небезопасная конфигурация для APP_ENV=production: %s", strings.Join(problems, "; "))
		}
		log.Warn("insecure config: fine for local development, fix before deploying", "problems", problems)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	var store *storage.Store
	var err error
	// БД в docker-compose может подниматься дольше приложения — несколько попыток подключения.
	for attempt := 1; attempt <= 15; attempt++ {
		store, err = storage.New(ctx, cfg.DatabaseURL)
		if err == nil {
			break
		}
		log.Warn("db not ready, retrying", "attempt", attempt, "err", err)
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(2 * time.Second):
		}
	}
	if err != nil {
		return err
	}
	defer store.Close()
	store.RegisterMetrics(metrics.Default)
	if err := store.Migrate(ctx); err != nil {
		return err
	}

	provider, err := llm.New(cfg.LLM)
	if err != nil {
		return err
	}
	instrumented := &llm.Instrumented{P: provider, Log: store, Timeout: cfg.LLM.Timeout}
	svc := service.New(store, instrumented, cfg, log)

	if cfg.SeedOnStart {
		// под общей блокировкой: два сервера, стартующие на пустой базе, не зальют демо-данные дважды
		err := store.WithAdvisoryLock(ctx, "seed", func() error { return seed.Run(ctx, store, svc, log, cfg.Production) })
		if err != nil {
			return err
		}
	}
	cat, err := svc.ReloadCatalog(ctx)
	if err != nil {
		return err
	}
	if sem := setupSemantic(ctx, cfg, store, log); sem != nil {
		svc.SetSemantic(sem)
		// первая индексация синхронно: к старту HTTP поиск уже работает
		// (в pgvector индекс переживает перезапуски — пересчитываются только изменения)
		syncCtx, cancel := context.WithTimeout(ctx, 5*time.Minute)
		if _, err := sem.Sync(syncCtx, cat, false); err != nil {
			log.Warn("semantic index: initial sync failed, will retry on next catalog reload", "err", err)
		}
		cancel()
	}

	srv := &http.Server{
		Addr:              cfg.HTTPAddr,
		Handler:           httpapi.New(svc, cfg, log).Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       120 * time.Second,
		// WriteTimeout не задаём: SSE-ответы и генерация траекторий могут идти дольше минуты.
	}
	// напоминания о мероприятиях, отставании от плана, новых вакансиях и дайджест недели
	go svc.RunNotifier(ctx, cfg.NotifyInterval)
	setupTelegram(ctx, cfg.Telegram, svc, log)

	errCh := make(chan error, 1)
	go func() {
		log.Info("server started", "addr", cfg.HTTPAddr, "llm", provider.Name())
		errCh <- srv.ListenAndServe()
	}()
	select {
	case <-ctx.Done():
	case err := <-errCh:
		if !errors.Is(err, http.ErrServerClosed) {
			return err
		}
	}
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	log.Info("shutting down")
	return srv.Shutdown(shutdownCtx)
}
