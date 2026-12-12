package httpapi

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/pulse/career-assistant/internal/config"
	"github.com/pulse/career-assistant/internal/domain"
	"github.com/pulse/career-assistant/internal/llm"
	"github.com/pulse/career-assistant/internal/service"
	"github.com/pulse/career-assistant/internal/storage"
)

// Матрица доступа: каждый маршрут из server.go проверяется для каждой роли на настоящей базе.
// Без токена — 401; роль вне политики — 403; разрешённая роль проходит проверку прав (дальше
// обработчик может вернуть 400/404 на пустой запрос — это не ошибка доступа).
// Нужен PULSE_TEST_DATABASE_URL, как у интеграционных тестов хранилища.

var reRoute = regexp.MustCompile(`mux\.Handle\("(\w+) (\S+)", (\w+)\(`)

// policy — кто проходит каждую обёртку.
var policy = map[string][]domain.UserRole{
	"auth":    {domain.RoleStudent, domain.RoleCurator, domain.RoleMethodist, domain.RoleAdmin},
	"staff":   {domain.RoleCurator, domain.RoleAdmin},
	"content": {domain.RoleMethodist, domain.RoleCurator, domain.RoleAdmin},
	"admin":   {domain.RoleAdmin},
}

// personalData — маршруты с персональными данными студентов: только куратор и админ, что бы ни
// поменялось в обёртках. Независимая от server.go проверка политики.
var personalData = []string{
	"/api/v1/admin/students", "/api/v1/admin/risks", "/api/v1/admin/ability-tests", "/api/v1/admin/notes", "/api/v1/admin/tasks",
	"/api/v1/admin/broadcasts", "/api/v1/admin/reports", "/api/v1/admin/safety-flags", "/api/v1/admin/users",
	"/api/v1/admin/analytics/overview", "/api/v1/admin/analytics/funnel", "/api/v1/admin/analytics/cohorts",
	"/api/v1/admin/analytics/outcomes", "/api/v1/admin/analytics/applications", "/api/v1/admin/analytics/llm-usage",
	"/api/v1/admin/events/", "/api/v1/admin/experiments",
}

// skipAllowed — маршруты, которые нельзя вызывать от имени разрешённой роли: они меняют саму учётную запись.
var skipAllowed = map[string]bool{"DELETE /api/v1/me": true}

type route struct{ method, path, wrapper string }

func routes(t *testing.T) []route {
	src, err := os.ReadFile("server.go")
	if err != nil {
		t.Fatal(err)
	}
	var out []route
	for _, m := range reRoute.FindAllStringSubmatch(string(src), -1) {
		p := regexp.MustCompile(`\{[^}]+\}`).ReplaceAllString(m[2], "00000000-0000-0000-0000-00000000000f")
		out = append(out, route{m[1], p, m[3]})
	}
	if len(out) < 100 {
		t.Fatalf("нашлось только %d маршрутов — изменился формат server.go?", len(out))
	}
	return out
}

func TestAccessMatrix(t *testing.T) {
	dsn := os.Getenv("PULSE_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("PULSE_TEST_DATABASE_URL не задан — проверка прав пропущена")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	store := tempStore(t, ctx, dsn)
	cfg := config.Load()
	cfg.JWTSecret, cfg.IntegrationKey = "access-matrix-secret-0123456789abcdef", "k-integration"
	cfg.ChatRateLimit, cfg.GenerateRateLimit, cfg.WriteRateLimit = 10000, 10000, 10000
	cfg.RateLimitBackend = "memory"
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	svc := service.New(store, llm.NewMock(), cfg, log)
	srv := httptest.NewServer(New(svc, cfg, log).Handler())
	defer srv.Close()

	tokens := map[domain.UserRole]string{}
	for _, role := range []domain.UserRole{domain.RoleStudent, domain.RoleCurator, domain.RoleMethodist, domain.RoleAdmin} {
		email := fmt.Sprintf("%s-%d@access.test", role, time.Now().UnixNano())
		if _, err := svc.CreateStaff(ctx, email, "password-123", string(role), role); err != nil {
			t.Fatal(err)
		}
		res, err := svc.Login(ctx, email, "password-123")
		if err != nil {
			t.Fatal(err)
		}
		tokens[role] = res.Token
	}

	call := func(r route, header, value string) int {
		req, _ := http.NewRequestWithContext(ctx, r.method, srv.URL+r.path, strings.NewReader("{}"))
		req.Header.Set("Content-Type", "application/json")
		if header != "" {
			req.Header.Set(header, value)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("%s %s: %v", r.method, r.path, err)
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
		return resp.StatusCode
	}

	checked := 0
	for _, r := range routes(t) {
		name := r.method + " " + r.path
		if r.wrapper == "integration" {
			if code := call(r, "", ""); code != 401 {
				t.Errorf("%s без ключа: %d, ожидали 401", name, code)
			}
			if code := call(r, "X-API-Key", "wrong"); code != 401 {
				t.Errorf("%s с чужим ключом: %d, ожидали 401", name, code)
			}
			continue
		}
		allowed, ok := policy[r.wrapper]
		if !ok {
			t.Errorf("%s: неизвестная обёртка %q — добавьте её в policy", name, r.wrapper)
			continue
		}
		if code := call(r, "", ""); code != 401 {
			t.Errorf("%s без токена: %d, ожидали 401", name, code)
		}
		if code := call(r, "Authorization", "Bearer not-a-token"); code != 401 {
			t.Errorf("%s с поддельным токеном: %d, ожидали 401", name, code)
		}
		for role, tok := range tokens {
			ok := false
			for _, a := range allowed {
				ok = ok || a == role
			}
			if ok && skipAllowed[strings.TrimSuffix(name, "/")] {
				continue
			}
			code := call(r, "Authorization", "Bearer "+tok)
			switch {
			case !ok && code != 403:
				t.Errorf("%s для %s: %d, ожидали 403", name, role, code)
			case ok && (code == 401 || code == 403):
				t.Errorf("%s для %s: %d, роль должна проходить", name, role, code)
			}
			checked++
		}
		for _, p := range personalData {
			if strings.HasPrefix(r.path, p) && r.wrapper != "staff" && r.wrapper != "admin" {
				t.Errorf("%s: персональные данные студентов под обёрткой %q — разрешено только staff/admin", name, r.wrapper)
			}
		}
	}
	t.Logf("проверено %d пар «маршрут × роль»", checked)
}

// tempStore — отдельная временная база с миграциями, удаляется после теста.
func tempStore(t *testing.T, ctx context.Context, dsn string) *storage.Store {
	t.Helper()
	u, err := url.Parse(dsn)
	if err != nil {
		t.Fatal(err)
	}
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	name := fmt.Sprintf("pulse_access_%d", time.Now().UnixNano()%1_000_000_000)
	if _, err := conn.Exec(ctx, "CREATE DATABASE "+name); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = conn.Exec(context.Background(), "DROP DATABASE IF EXISTS "+name+" WITH (FORCE)")
		conn.Close(context.Background())
	})
	u.Path = "/" + name
	store, err := storage.New(ctx, u.String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(store.Close)
	if err := store.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	return store
}
