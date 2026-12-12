// Package storage — слой хранения на PostgreSQL (pgx v5).
package storage

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/pulse/career-assistant/internal/domain"
)

//go:embed migrations/*.sql
var migrationsFS embed.FS

type Store struct {
	pool *pgxpool.Pool
}

func New(ctx context.Context, dsn string) (*Store, error) {
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		return nil, fmt.Errorf("parse dsn: %w", err)
	}
	cfg.MaxConns = 20
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("connect: %w", err)
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("ping: %w", err)
	}
	return &Store{pool: pool}, nil
}

func (s *Store) Close() { s.pool.Close() }

func (s *Store) Ping(ctx context.Context) error { return s.pool.Ping(ctx) }

// WithAdvisoryLock выполняет fn, удерживая общую для всех экземпляров сервиса блокировку name
// (pg_advisory_lock на отдельном соединении). Нужна там, где два сервера, запущенные одновременно,
// не должны делать одно и то же: миграции, заполнение пустой базы демо-данными.
func (s *Store) WithAdvisoryLock(ctx context.Context, name string, fn func() error) error {
	conn, err := s.pool.Acquire(ctx)
	if err != nil {
		return err
	}
	defer conn.Release()
	if _, err := conn.Exec(ctx, `SELECT pg_advisory_lock(hashtextextended($1, 0))`, "pulse:"+name); err != nil {
		return fmt.Errorf("advisory lock %s: %w", name, err)
	}
	defer func() {
		// разблокировка не должна зависеть от отменённого контекста запуска
		uctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if _, err := conn.Exec(uctx, `SELECT pg_advisory_unlock(hashtextextended($1, 0))`, "pulse:"+name); err != nil {
			conn.Conn().Close(uctx) //nolint:errcheck // закрытое соединение снимает блокировку
		}
	}()
	return fn()
}

// Migrate применяет встроенные SQL-миграции по порядку имён файлов. Несколько экземпляров,
// стартующих одновременно, применяют их по очереди: второй увидит, что всё уже сделано.
func (s *Store) Migrate(ctx context.Context) error {
	return s.WithAdvisoryLock(ctx, "migrate", func() error { return s.migrate(ctx) })
}

func (s *Store) migrate(ctx context.Context) error {
	if _, err := s.pool.Exec(ctx, `CREATE TABLE IF NOT EXISTS schema_migrations (
		version TEXT PRIMARY KEY, applied_at TIMESTAMPTZ NOT NULL DEFAULT now())`); err != nil {
		return err
	}
	entries, err := fs.ReadDir(migrationsFS, "migrations")
	if err != nil {
		return err
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".sql") {
			names = append(names, e.Name())
		}
	}
	sort.Strings(names)
	for _, name := range names {
		var exists bool
		if err := s.pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM schema_migrations WHERE version=$1)`, name).Scan(&exists); err != nil {
			return err
		}
		if exists {
			continue
		}
		body, err := migrationsFS.ReadFile("migrations/" + name)
		if err != nil {
			return err
		}
		err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, string(body)); err != nil {
				return fmt.Errorf("migration %s: %w", name, err)
			}
			_, err := tx.Exec(ctx, `INSERT INTO schema_migrations(version) VALUES ($1)`, name)
			return err
		})
		if err != nil {
			return err
		}
	}
	return nil
}

// ---------- helpers ----------

func mapErr(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.ErrNotFound
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		// Текст ошибки PostgreSQL (имена таблиц, ограничений, значения ключей) клиенту не отдаём:
		// наружу уходит понятное сообщение, а подробности остаются в журнале сервера.
		switch pgErr.Code {
		case "23505":
			slog.Debug("unique violation", "constraint", pgErr.ConstraintName, "detail", pgErr.Detail)
			return &safeErr{kind: domain.ErrConflict, msg: conflictMessage(pgErr.ConstraintName), cause: err}
		case "23503":
			slog.Debug("foreign key violation", "constraint", pgErr.ConstraintName)
			return &safeErr{kind: domain.ErrValidation, msg: "ссылка на несуществующий объект", cause: err}
		case "22P02":
			return &safeErr{kind: domain.ErrValidation, msg: "некорректный идентификатор или формат значения", cause: err}
		case "23514", "22001", "22003":
			return &safeErr{kind: domain.ErrValidation, msg: "значение не проходит проверку", cause: err}
		}
	}
	return err
}

// safeErr — ошибка с безопасным для клиента текстом. Error() отдаёт только его,
// Unwrap — и вид ошибки (для статуса HTTP), и исходную ошибку базы (для журнала).
type safeErr struct {
	kind  error
	msg   string
	cause error
}

func (e *safeErr) Error() string   { return e.kind.Error() + ": " + e.msg }
func (e *safeErr) Unwrap() []error { return []error{e.kind, e.cause} }

func conflictMessage(constraint string) string {
	switch {
	case strings.Contains(constraint, "email"):
		return "пользователь с таким email уже существует"
	case strings.Contains(constraint, "applications_user_vacancy"):
		return "отклик на эту вакансию уже есть в трекере"
	case strings.Contains(constraint, "external"):
		return "запись с таким внешним идентификатором уже существует"
	default:
		return "такая запись уже существует"
	}
}

// nz гарантирует, что nil-слайс будет сохранён как пустой JSON-массив.
func nz[T any](s []T) []T {
	if s == nil {
		return []T{}
	}
	return s
}

func nullable(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// RegisterMetrics публикует состояние пула соединений с базой.
func (s *Store) RegisterMetrics(r interface {
	Gauge(name, help string, fn func() float64)
}) {
	r.Gauge("pulse_db_pool_acquired_conns", "Занятые соединения пула БД.", func() float64 { return float64(s.pool.Stat().AcquiredConns()) })
	r.Gauge("pulse_db_pool_idle_conns", "Свободные соединения пула БД.", func() float64 { return float64(s.pool.Stat().IdleConns()) })
	r.Gauge("pulse_db_pool_max_conns", "Размер пула БД.", func() float64 { return float64(s.pool.Stat().MaxConns()) })
	r.Gauge("pulse_db_pool_wait_total", "Сколько раз запросу пришлось ждать соединение.", func() float64 { return float64(s.pool.Stat().EmptyAcquireCount()) })
}
