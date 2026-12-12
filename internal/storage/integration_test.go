package storage

// Интеграционные тесты на настоящем PostgreSQL (с pgvector). Запускаются, только если задан
// PULSE_TEST_DATABASE_URL — строка подключения с правом CREATE DATABASE. Для прогона создаётся
// отдельная временная база, после тестов она удаляется; рабочие данные не затрагиваются.
//
//	PULSE_TEST_DATABASE_URL=postgres://pulse:pulse@localhost:5432/pulse?sslmode=disable go test ./internal/storage/

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/pulse/career-assistant/internal/domain"
)

var itStore *Store

func TestMain(m *testing.M) {
	os.Exit(runMain(m))
}

func runMain(m *testing.M) int {
	admin := os.Getenv("PULSE_TEST_DATABASE_URL")
	if admin == "" {
		return m.Run() // интеграционные тесты пропустятся
	}
	ctx := context.Background()
	u, err := url.Parse(admin)
	if err != nil {
		fmt.Fprintln(os.Stderr, "PULSE_TEST_DATABASE_URL: нужен URL вида postgres://user:pass@host:port/db:", err)
		return 1
	}
	name := fmt.Sprintf("pulse_it_%d_%d", os.Getpid(), time.Now().UnixNano()%1_000_000)
	conn, err := pgx.Connect(ctx, admin)
	if err != nil {
		fmt.Fprintln(os.Stderr, "connect:", err)
		return 1
	}
	defer conn.Close(ctx)
	if _, err := conn.Exec(ctx, "CREATE DATABASE "+name); err != nil {
		fmt.Fprintln(os.Stderr, "create database:", err)
		return 1
	}
	defer conn.Exec(ctx, "DROP DATABASE IF EXISTS "+name+" WITH (FORCE)") //nolint:errcheck

	u.Path = "/" + name
	itStore, err = New(ctx, u.String())
	if err != nil {
		fmt.Fprintln(os.Stderr, "open:", err)
		return 1
	}
	defer itStore.Close()
	if err := itStore.Migrate(ctx); err != nil {
		fmt.Fprintln(os.Stderr, "migrate:", err)
		return 1
	}
	return m.Run()
}

func needDB(t *testing.T) (*Store, context.Context) {
	t.Helper()
	if itStore == nil {
		t.Skip("PULSE_TEST_DATABASE_URL не задан — интеграционный тест пропущен")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	t.Cleanup(cancel)
	return itStore, ctx
}

var userSeq struct {
	sync.Mutex
	n int
}

func newUser(t *testing.T, s *Store, ctx context.Context) string {
	t.Helper()
	userSeq.Lock()
	userSeq.n++
	n := userSeq.n
	userSeq.Unlock()
	u := &domain.User{Email: fmt.Sprintf("it%d_%d@test.local", n, time.Now().UnixNano()), PasswordHash: "x", FullName: "Тест", Role: domain.RoleStudent}
	if err := s.CreateUser(ctx, u); err != nil {
		t.Fatalf("create user: %v", err)
	}
	return u.ID
}

func newEvent(t *testing.T, s *Store, ctx context.Context, capacity int, startsIn time.Duration) string {
	t.Helper()
	e := &domain.Event{Title: "Встреча с экспертом", Kind: "meetup", StartsAt: time.Now().Add(startsIn), DurationMin: 60, Format: "online", Capacity: capacity}
	if err := s.UpsertEvent(ctx, e); err != nil {
		t.Fatalf("event: %v", err)
	}
	return e.ID
}

func TestIntegrationMigrateIsIdempotent(t *testing.T) {
	s, ctx := needDB(t)
	if err := s.Migrate(ctx); err != nil {
		t.Fatalf("повторная миграция: %v", err)
	}
	var n int
	if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM schema_migrations`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	files, _ := migrationsFS.ReadDir("migrations")
	if n != len(files) {
		t.Fatalf("применено %d миграций из %d", n, len(files))
	}
}

func TestIntegrationCreateUserAndSafeErrors(t *testing.T) {
	s, ctx := needDB(t)
	u := &domain.User{Email: "Dup@Test.local", PasswordHash: "x", FullName: "A", Role: domain.RoleStudent}
	if err := s.CreateUser(ctx, u); err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetProfile(ctx, u.ID); err != nil {
		t.Fatalf("профиль должен создаваться вместе с пользователем: %v", err)
	}
	err := s.CreateUser(ctx, &domain.User{Email: "Dup@Test.local", PasswordHash: "x", Role: domain.RoleStudent})
	if !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("дубликат email: ожидали ErrConflict, получили %v", err)
	}
	if !strings.Contains(err.Error(), "email уже существует") || strings.Contains(err.Error(), "users_email_key") {
		t.Fatalf("текст ошибки раскрывает детали базы или непонятен: %q", err.Error())
	}
	if _, err := s.UserByID(ctx, "not-a-uuid"); !errors.Is(err, domain.ErrValidation) || strings.Contains(err.Error(), "uuid") {
		t.Fatalf("некорректный id: %v", err)
	}
	if _, err := s.UserByID(ctx, "00000000-0000-0000-0000-000000000000"); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("нет пользователя: %v", err)
	}
	if _, err := s.AddPortfolioItem(ctx, &domain.PortfolioItem{UserID: "00000000-0000-0000-0000-000000000000", Kind: "project", Title: "x", OccurredAt: time.Now()}); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("внешний ключ: ожидали ErrValidation, получили %v", err)
	}
}

// Параллельные изменения профиля не теряют друг друга (SELECT … FOR UPDATE).
func TestIntegrationConcurrentProfileUpdates(t *testing.T) {
	s, ctx := needDB(t)
	uid := newUser(t, s, ctx)
	const n = 20
	var wg sync.WaitGroup
	errs := make(chan error, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, err := s.UpdateProfile(ctx, uid, func(p *domain.StudentProfile) error {
				p.Skills = append(p.Skills, domain.SkillLevel{Skill: fmt.Sprintf("s%02d", i), Level: 1})
				return nil
			})
			errs <- err
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	p, err := s.GetProfile(ctx, uid)
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Skills) != n {
		t.Fatalf("после %d параллельных правок в профиле %d навыков — изменения потерялись", n, len(p.Skills))
	}
	// ошибка внутри fn откатывает транзакцию
	_, err = s.UpdateProfile(ctx, uid, func(p *domain.StudentProfile) error {
		p.City = "Казань"
		return domain.ErrValidation
	})
	if !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("ошибка fn должна вернуться: %v", err)
	}
	if p, _ = s.GetProfile(ctx, uid); p.City != "" {
		t.Fatalf("изменение после ошибки сохранилось: %q", p.City)
	}
}

// Прирост за курс начисляется ровно один раз, даже при одновременных запросах.
func TestIntegrationCreditCourseOnce(t *testing.T) {
	s, ctx := needDB(t)
	uid := newUser(t, s, ctx)
	var wg sync.WaitGroup
	var mu sync.Mutex
	credited := 0
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ok, err := s.CreditCourse(ctx, uid, "course-sql", func(p *domain.StudentProfile) error {
				p.Skills = append(p.Skills, domain.SkillLevel{Skill: "sql", Level: 1, Source: "course"})
				return nil
			})
			if err != nil {
				t.Error(err)
				return
			}
			if ok {
				mu.Lock()
				credited++
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	p, _ := s.GetProfile(ctx, uid)
	if credited != 1 || len(p.Skills) != 1 {
		t.Fatalf("начислено %d раз, навыков в профиле %d; ожидали 1 и 1", credited, len(p.Skills))
	}
}

// 15 одновременных записей на 3 места: 3 участника и очередь 1..12 без повторов.
func TestIntegrationEventWaitlist(t *testing.T) {
	s, ctx := needDB(t)
	ev := newEvent(t, s, ctx, 3, 48*time.Hour)
	users := make([]string, 15)
	for i := range users {
		users[i] = newUser(t, s, ctx)
	}
	var wg sync.WaitGroup
	for _, uid := range users {
		wg.Add(1)
		go func(uid string) {
			defer wg.Done()
			if _, err := s.RegisterForEvent(ctx, ev, uid, time.Now()); err != nil {
				t.Error(err)
			}
		}(uid)
	}
	wg.Wait()
	reg, wait, err := s.EventCounts(ctx, ev)
	if err != nil || reg != 3 || wait != 12 {
		t.Fatalf("записано %d, в очереди %d (%v); ожидали 3 и 12", reg, wait, err)
	}
	var positions []int
	var registered []string
	for _, uid := range users {
		r, err := s.GetRegistration(ctx, ev, uid)
		if err != nil {
			t.Fatal(err)
		}
		if r.Status == "waitlisted" {
			positions = append(positions, r.Position)
		} else {
			registered = append(registered, uid)
		}
	}
	sort.Ints(positions)
	for i, p := range positions {
		if p != i+1 {
			t.Fatalf("места в очереди %v — ожидали 1..12 без повторов", positions)
		}
	}

	// повторная запись идемпотентна
	again, err := s.RegisterForEvent(ctx, ev, registered[0], time.Now())
	if err != nil || again.Status != "registered" {
		t.Fatalf("повторная запись: %v %v", again, err)
	}

	// отмена участника переводит первого из очереди и создаёт ему уведомление в той же транзакции
	var first string
	for _, uid := range users {
		if r, _ := s.GetRegistration(ctx, ev, uid); r.Status == "waitlisted" && r.Position == 1 {
			first = uid
		}
	}
	promoted, err := s.CancelRegistration(ctx, ev, registered[0], func(title string, at time.Time) domain.Notification {
		return domain.Notification{Kind: "event_seat", Title: "Освободилось место: " + title, DedupKey: "it-seat-" + ev}
	})
	if err != nil || promoted == nil || promoted.UserID != first {
		t.Fatalf("перевели %v (%v), ожидали первого в очереди %s", promoted, err, first)
	}
	list, unread, err := s.ListNotifications(ctx, first, true, 10)
	if err != nil || unread != 1 || len(list) != 1 || list[0].Kind != "event_seat" {
		t.Fatalf("уведомление о месте: %v unread=%d %v", list, unread, err)
	}
	if reg, wait, _ = s.EventCounts(ctx, ev); reg != 3 || wait != 11 {
		t.Fatalf("после отмены: записано %d, в очереди %d; ожидали 3 и 11", reg, wait)
	}
	if _, err := s.CancelRegistration(ctx, ev, registered[0], nil); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("повторная отмена: ожидали ErrNotFound, получили %v", err)
	}
	// вернувшийся после отмены встаёт в конец очереди
	back, err := s.RegisterForEvent(ctx, ev, registered[0], time.Now())
	if err != nil || back.Status != "waitlisted" || back.Position != 12 {
		t.Fatalf("повторная запись после отмены: %+v %v; ожидали место 12", back, err)
	}

	// посещение
	att, err := s.SetAttendance(ctx, ev, first, true)
	if err != nil || att.Status != "attended" {
		t.Fatalf("посещение: %v %v", att, err)
	}
	if _, err := s.SetAttendance(ctx, ev, back.UserID, true); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("посещение из очереди должно отклоняться: %v", err)
	}
}

func TestIntegrationPastEventRejected(t *testing.T) {
	s, ctx := needDB(t)
	ev := newEvent(t, s, ctx, 0, -time.Hour)
	if _, err := s.RegisterForEvent(ctx, ev, newUser(t, s, ctx), time.Now()); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("запись на прошедшее мероприятие: %v", err)
	}
}

func TestIntegrationNotificationsDedup(t *testing.T) {
	s, ctx := needDB(t)
	uid := newUser(t, s, ctx)
	n := domain.Notification{UserID: uid, Kind: "weekly_digest", Title: "План на неделю", DedupKey: "digest:" + uid + ":it"}
	ok1, err1 := s.AddNotification(ctx, &n)
	n2 := n
	ok2, err2 := s.AddNotification(ctx, &n2)
	if err1 != nil || err2 != nil || !ok1 || ok2 {
		t.Fatalf("дедупликация: %v/%v %v/%v", ok1, err1, ok2, err2)
	}
	if _, err := s.AddNotification(ctx, &domain.Notification{UserID: uid, Kind: "new_vacancy", Title: "Вакансия"}); err != nil {
		t.Fatal(err)
	}
	_, unread, _ := s.ListNotifications(ctx, uid, false, 10)
	if unread != 2 {
		t.Fatalf("непрочитанных %d, ожидали 2", unread)
	}
	marked, err := s.MarkNotificationsRead(ctx, uid, []string{n.ID})
	if err != nil || marked != 1 {
		t.Fatalf("отметка: %d %v", marked, err)
	}
	other := newUser(t, s, ctx)
	if m, _ := s.MarkNotificationsRead(ctx, other, nil); m != 0 {
		t.Fatalf("чужой пользователь отметил %d чужих уведомлений", m)
	}
	if _, unread, _ = s.ListNotifications(ctx, uid, false, 10); unread != 1 {
		t.Fatalf("после отметки непрочитанных %d, ожидали 1", unread)
	}
}

func plan(uid, title, status string) domain.Trajectory {
	return domain.Trajectory{UserID: uid, Kind: domain.TrajectoryKind("nearest"), Title: title, Status: status, Source: "rules",
		Breakdown: map[string]float64{}, Steps: []domain.TrajectoryStep{{Order: 1, Kind: domain.StepAction, Title: "Шаг", WeekFrom: 1, WeekTo: 2}}}
}

func TestIntegrationTrajectories(t *testing.T) {
	s, ctx := needDB(t)
	uid := newUser(t, s, ctx)

	active := plan(uid, "Принятая", "proposed")
	if err := s.SaveTrajectory(ctx, &active); err != nil {
		t.Fatal(err)
	}
	if err := s.UpdateTrajectoryStatus(ctx, active.ID, "active"); err != nil {
		t.Fatal(err)
	}
	got, _ := s.GetTrajectory(ctx, active.ID)
	if got.StartedAt == nil {
		t.Fatal("started_at не выставлен при принятии")
	}
	started := *got.StartedAt
	_ = s.UpdateTrajectoryStatus(ctx, active.ID, "proposed")
	_ = s.UpdateTrajectoryStatus(ctx, active.ID, "active")
	if got, _ = s.GetTrajectory(ctx, active.ID); !got.StartedAt.Equal(started) {
		t.Fatal("повторное принятие не должно сдвигать started_at")
	}

	// перегенерация архивирует только непринятые
	if err := s.ReplaceProposed(ctx, uid, []domain.Trajectory{plan(uid, "A", "proposed"), plan(uid, "B", "proposed")}); err != nil {
		t.Fatal(err)
	}
	if err := s.ReplaceProposed(ctx, uid, []domain.Trajectory{plan(uid, "C", "proposed")}); err != nil {
		t.Fatal(err)
	}
	prop, _ := s.ListTrajectories(ctx, uid, "proposed")
	act, _ := s.ListTrajectories(ctx, uid, "active")
	if len(prop) != 1 || prop[0].Title != "C" || len(act) != 1 {
		t.Fatalf("после перегенерации: proposed=%d active=%d", len(prop), len(act))
	}
	// сбой посередине не оставляет полупустого списка: вторая траектория ссылается на несуществующую роль
	bad := plan(uid, "D", "proposed")
	bad.RoleID = "00000000-0000-0000-0000-000000000000"
	if err := s.ReplaceProposed(ctx, uid, []domain.Trajectory{plan(uid, "E", "proposed"), bad}); err == nil {
		t.Fatal("ожидали ошибку внешнего ключа")
	}
	if prop, _ = s.ListTrajectories(ctx, uid, "proposed"); len(prop) != 1 || prop[0].Title != "C" {
		t.Fatalf("откат не сработал: %d proposed", len(prop))
	}

	// две одновременные перестройки одной версии: успешна ровно одна
	var wg sync.WaitGroup
	results := make([]error, 2)
	news := []domain.Trajectory{plan(uid, "R1", "active"), plan(uid, "R2", "active")}
	for i := range news {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			results[i] = s.ReplaceTrajectory(ctx, active.ID, &news[i])
		}(i)
	}
	wg.Wait()
	ok, conflict := 0, 0
	winner := ""
	for i, err := range results {
		switch {
		case err == nil:
			ok++
			winner = news[i].ID
		case errors.Is(err, domain.ErrConflict):
			conflict++
		default:
			t.Fatal(err)
		}
	}
	if ok != 1 || conflict != 1 {
		t.Fatalf("одновременные перестройки: успешных %d, конфликтов %d", ok, conflict)
	}
	old, _ := s.GetTrajectory(ctx, active.ID)
	if old.Status != "archived" || old.ReplacedBy != winner {
		t.Fatalf("старая версия: status=%s replaced_by=%s, ожидали archived и %s", old.Status, old.ReplacedBy, winner)
	}

	// шаг: статус и время завершения
	nt, _ := s.GetTrajectory(ctx, winner)
	if err := s.UpdateStepStatus(ctx, nt.Steps[0].ID, "done"); err != nil {
		t.Fatal(err)
	}
	st, owner, err := s.GetStep(ctx, nt.Steps[0].ID)
	if err != nil || st.Status != "done" || st.CompletedAt == nil || owner != uid {
		t.Fatalf("шаг: %+v owner=%s %v", st, owner, err)
	}
}

func TestIntegrationPortfolio(t *testing.T) {
	s, ctx := needDB(t)
	uid := newUser(t, s, ctx)
	auto := domain.PortfolioItem{UserID: uid, Kind: "course", Title: "SQL", Source: "trajectory", RefKind: "course", RefID: "c1", OccurredAt: time.Now()}
	first, err := s.AddPortfolioItem(ctx, &auto)
	dup := auto
	second, err2 := s.AddPortfolioItem(ctx, &dup)
	if err != nil || err2 != nil || !first || second {
		t.Fatalf("автозапись должна добавляться один раз: %v/%v %v/%v", first, err, second, err2)
	}
	for i := 0; i < 2; i++ { // ручные записи без ref_id не дедуплицируются
		m := domain.PortfolioItem{UserID: uid, Kind: "project", Title: "Пет-проект", Source: "manual", OccurredAt: time.Now()}
		if ok, err := s.AddPortfolioItem(ctx, &m); err != nil || !ok {
			t.Fatalf("ручная запись: %v %v", ok, err)
		}
	}
	items, _ := s.ListPortfolio(ctx, uid)
	if len(items) != 3 {
		t.Fatalf("записей %d, ожидали 3", len(items))
	}
	auto.Hidden = true
	auto.Title = "SQL с нуля"
	if err := s.UpdatePortfolioItem(ctx, &auto); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.GetPortfolioItem(ctx, auto.ID); !got.Hidden || got.Title != "SQL с нуля" {
		t.Fatalf("обновление: %+v", got)
	}
	if err := s.DeletePortfolioItem(ctx, auto.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetPortfolioItem(ctx, auto.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("после удаления: %v", err)
	}
}

// Общий лимит: одновременные попытки с разных соединений считаются строго, окно сдвигается.
func TestIntegrationRateLimit(t *testing.T) {
	s, ctx := needDB(t)
	var wg sync.WaitGroup
	var mu sync.Mutex
	allowed := 0
	for i := 0; i < 12; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ok, err := s.RateHit(ctx, "chat", "k1", 5, time.Minute)
			if err != nil {
				t.Error(err)
				return
			}
			if ok {
				mu.Lock()
				allowed++
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	if allowed != 5 {
		t.Fatalf("пропущено %d из 12 при лимите 5", allowed)
	}
	if ok, _ := s.RateHit(ctx, "login", "k1", 5, time.Minute); !ok {
		t.Fatal("другой лимит с тем же ключом считается отдельно")
	}
	// короткое окно: после его окончания снова можно
	if ok, _ := s.RateHit(ctx, "short", "k2", 1, 300*time.Millisecond); !ok {
		t.Fatal("первая попытка")
	}
	if ok, _ := s.RateHit(ctx, "short", "k2", 1, 300*time.Millisecond); ok {
		t.Fatal("вторая попытка в окне должна отклоняться")
	}
	time.Sleep(400 * time.Millisecond)
	if ok, _ := s.RateHit(ctx, "short", "k2", 1, 300*time.Millisecond); !ok {
		t.Fatal("после окна попытка должна проходить")
	}
	var hits int
	if err := s.pool.QueryRow(ctx, `SELECT cardinality(hits) FROM rate_limits WHERE bucket='chat' AND key_hash='k1'`).Scan(&hits); err != nil || hits != 5 {
		t.Fatalf("отклонённые попытки не должны записываться в окно: %d %v", hits, err)
	}
	if _, err := s.pool.Exec(ctx, `UPDATE rate_limits SET updated_at = now() - interval '2 days' WHERE bucket='short'`); err != nil {
		t.Fatal(err)
	}
	if n, err := s.PurgeRateLimits(ctx, 24*time.Hour); err != nil || n != 1 {
		t.Fatalf("очистка: %d %v", n, err)
	}
}

// Блокировка запуска: пока её держит один экземпляр, второй ждёт.
func TestIntegrationAdvisoryLock(t *testing.T) {
	s, ctx := needDB(t)
	var mu sync.Mutex
	inside, maxInside := 0, 0
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			err := s.WithAdvisoryLock(ctx, "it-test", func() error {
				mu.Lock()
				inside++
				if inside > maxInside {
					maxInside = inside
				}
				mu.Unlock()
				time.Sleep(30 * time.Millisecond)
				mu.Lock()
				inside--
				mu.Unlock()
				return nil
			})
			if err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if maxInside != 1 {
		t.Fatalf("внутри блокировки одновременно было %d", maxInside)
	}
	// параллельные миграции не падают
	errs := make(chan error, 3)
	for i := 0; i < 3; i++ {
		go func() { errs <- s.Migrate(ctx) }()
	}
	for i := 0; i < 3; i++ {
		if err := <-errs; err != nil {
			t.Fatal(err)
		}
	}
}

// Попытки проверки навыка: продолжение начатой, лимит в сутки, одна отправка, истечение времени.
func TestIntegrationSkillChecks(t *testing.T) {
	s, ctx := needDB(t)
	uid := newUser(t, s, ctx)
	items := []map[string]any{{"q": "sql-2-1", "p": []int{1, 0, 2, 3}}}

	a1, created, err := s.StartSkillCheck(ctx, uid, "sql", items, time.Minute, 2)
	if err != nil || !created {
		t.Fatalf("старт: %v %v", created, err)
	}
	again, created, err := s.StartSkillCheck(ctx, uid, "sql", items, time.Minute, 2)
	if err != nil || created || again.ID != a1.ID {
		t.Fatalf("повторный старт должен вернуть начатую попытку: %v %v", created, err)
	}

	setLevel := func(lvl float64) func(*domain.StudentProfile) error {
		return func(p *domain.StudentProfile) error {
			p.Skills = []domain.SkillLevel{{Skill: "sql", Level: lvl, Source: "verified"}}
			return nil
		}
	}
	// две одновременные отправки: засчитывается одна
	errs := make(chan error, 2)
	for i := 0; i < 2; i++ {
		go func() {
			_, err := s.FinishSkillCheck(ctx, a1.ID, uid, map[string]string{"sql-2-1": "B"}, 1, 1, 2, setLevel(2))
			errs <- err
		}()
	}
	e1, e2 := <-errs, <-errs
	if (e1 == nil) == (e2 == nil) || !(errors.Is(e1, domain.ErrConflict) || errors.Is(e2, domain.ErrConflict)) {
		t.Fatalf("двойная отправка: %v / %v", e1, e2)
	}
	if p, _ := s.GetProfile(ctx, uid); len(p.Skills) != 1 || p.Skills[0].Level != 2 {
		t.Fatalf("профиль после проверки: %+v", p.Skills)
	}
	if _, err := s.FinishSkillCheck(ctx, a1.ID, newUser(t, s, ctx), nil, 0, 0, 0, setLevel(0)); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("чужая попытка: %v", err)
	}

	// истёкшая попытка не принимается, а лимит в сутки считает и её
	a2, _, err := s.StartSkillCheck(ctx, uid, "sql", items, time.Millisecond, 2)
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(20 * time.Millisecond)
	if _, err := s.FinishSkillCheck(ctx, a2.ID, uid, nil, 0, 1, 0, setLevel(0)); !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("истёкшая попытка: %v", err)
	}
	if _, _, err := s.StartSkillCheck(ctx, uid, "sql", items, time.Minute, 2); !errors.Is(err, domain.ErrRateLimited) {
		t.Fatalf("третья попытка за сутки при лимите 2: %v", err)
	}
	if _, created, err := s.StartSkillCheck(ctx, uid, "python", items, time.Minute, 2); err != nil || !created {
		t.Fatalf("другой навык считается отдельно: %v", err)
	}
	stats, err := s.SkillCheckStats(ctx, uid)
	if err != nil || stats["sql"].AttemptsDay != 2 || stats["sql"].LastLevel == nil || *stats["sql"].LastLevel != 2 || stats["python"].OpenID == "" {
		t.Fatalf("сводка: %+v %v", stats, err)
	}
}

// Telegram: одноразовый код, переход чата между аккаунтами, очередь без повторной отправки.
func TestIntegrationTelegram(t *testing.T) {
	s, ctx := needDB(t)
	u1, u2 := newUser(t, s, ctx), newUser(t, s, ctx)
	// уведомление до привязки в Telegram не уходит
	_, _ = s.AddNotification(ctx, &domain.Notification{UserID: u1, Kind: "weekly_digest", Title: "старое"})
	time.Sleep(10 * time.Millisecond)

	if _, err := s.SaveTelegramCode(ctx, u1, "h1", time.Minute); err != nil {
		t.Fatal(err)
	}
	if uid, err := s.ConsumeTelegramCode(ctx, "h1", 1001, "ivan"); err != nil || uid != u1 {
		t.Fatalf("привязка: %s %v", uid, err)
	}
	if _, err := s.ConsumeTelegramCode(ctx, "h1", 1001, "ivan"); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("код одноразовый: %v", err)
	}
	if _, err := s.SaveTelegramCode(ctx, u2, "h2", time.Millisecond); err != nil {
		t.Fatal(err)
	}
	time.Sleep(20 * time.Millisecond)
	if _, err := s.ConsumeTelegramCode(ctx, "h2", 1002, ""); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("истёкший код: %v", err)
	}

	for i := 0; i < 5; i++ {
		_, _ = s.AddNotification(ctx, &domain.Notification{UserID: u1, Kind: "new_vacancy", Title: fmt.Sprintf("вакансия %d", i)})
	}
	_, _ = s.AddNotification(ctx, &domain.Notification{UserID: u2, Kind: "new_vacancy", Title: "не привязан"})

	// два экземпляра забирают очередь одновременно: каждое уведомление — ровно одному
	var wg sync.WaitGroup
	var mu sync.Mutex
	seen := map[string]int{}
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			items, err := s.ClaimTelegramOutbox(ctx, 10, time.Minute)
			if err != nil {
				t.Error(err)
				return
			}
			mu.Lock()
			for _, it := range items {
				seen[it.ID]++
				if it.ChatID != 1001 || it.Title == "старое" || it.Title == "не привязан" {
					t.Errorf("лишнее в очереди: %+v", it)
				}
			}
			mu.Unlock()
		}()
	}
	wg.Wait()
	if len(seen) != 5 {
		t.Fatalf("забрано %d уведомлений, ожидали 5", len(seen))
	}
	for id, n := range seen {
		if n != 1 {
			t.Fatalf("уведомление %s забрано %d раз", id, n)
		}
	}
	if again, _ := s.ClaimTelegramOutbox(ctx, 10, time.Minute); len(again) != 0 {
		t.Fatalf("арендованные уведомления не должны выдаваться повторно: %d", len(again))
	}
	// отправленное не возвращается, неудачное — возвращается после паузы
	ids := make([]string, 0, len(seen))
	for id := range seen {
		ids = append(ids, id)
	}
	for _, id := range ids[1:] {
		_ = s.MarkTelegramSent(ctx, id)
	}
	_ = s.MarkTelegramFailed(ctx, ids[0], "timeout", 0)
	retry, _ := s.ClaimTelegramOutbox(ctx, 10, time.Minute)
	if len(retry) != 1 || retry[0].ID != ids[0] || retry[0].Attempts != 2 {
		t.Fatalf("повтор неудачного: %+v", retry)
	}

	// фильтр по видам
	if err := s.SetTelegramKinds(ctx, u1, []string{"event_reminder"}); err != nil {
		t.Fatal(err)
	}
	_, _ = s.AddNotification(ctx, &domain.Notification{UserID: u1, Kind: "new_vacancy", Title: "не нужен"})
	_, _ = s.AddNotification(ctx, &domain.Notification{UserID: u1, Kind: "event_reminder", Title: "нужен"})
	got, _ := s.ClaimTelegramOutbox(ctx, 10, time.Minute)
	if len(got) != 1 || got[0].Title != "нужен" {
		t.Fatalf("фильтр по видам: %+v", got)
	}

	// чат переходит к другому аккаунту
	_, _ = s.SaveTelegramCode(ctx, u2, "h3", time.Minute)
	if uid, err := s.ConsumeTelegramCode(ctx, "h3", 1001, "ivan"); err != nil || uid != u2 {
		t.Fatalf("перепривязка: %v", err)
	}
	if _, err := s.TelegramLinkByUser(ctx, u1); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("старая привязка должна сняться: %v", err)
	}
	if ok, _ := s.DeleteTelegramLinkByChat(ctx, 1001); !ok {
		t.Fatal("/stop")
	}

	// только один экземпляр держит опрос бота
	rel, ok, err := s.TryAdvisoryLock(ctx, "it-poll")
	if err != nil || !ok {
		t.Fatalf("первый: %v %v", ok, err)
	}
	if _, ok2, _ := s.TryAdvisoryLock(ctx, "it-poll"); ok2 {
		t.Fatal("второй экземпляр не должен получить блокировку")
	}
	rel()
	rel2, ok3, _ := s.TryAdvisoryLock(ctx, "it-poll")
	if !ok3 {
		t.Fatal("после освобождения блокировку можно взять")
	}
	rel2()
}

// Аренда беседы: второй экземпляр не берёт занятую беседу, истёкшая аренда освобождается сама.
func TestIntegrationSessionLease(t *testing.T) {
	s, ctx := needDB(t)
	cs := &domain.ChatSession{UserID: newUser(t, s, ctx), Mode: "explore", Title: "lease"}
	if err := s.CreateSession(ctx, cs); err != nil {
		t.Fatal(err)
	}
	if ok, err := s.AcquireSessionLease(ctx, cs.ID, "a", time.Minute); !ok || err != nil {
		t.Fatalf("первый: %v %v", ok, err)
	}
	if ok, _ := s.AcquireSessionLease(ctx, cs.ID, "b", time.Minute); ok {
		t.Fatal("занятую беседу взять нельзя")
	}
	if ok, _ := s.RenewSessionLease(ctx, cs.ID, "b", time.Minute); ok {
		t.Fatal("чужую аренду продлить нельзя")
	}
	_ = s.ReleaseSessionLease(ctx, cs.ID, "b") // чужая — не снимается
	if ok, _ := s.AcquireSessionLease(ctx, cs.ID, "b", time.Minute); ok {
		t.Fatal("чужой release не должен снимать аренду")
	}
	_ = s.ReleaseSessionLease(ctx, cs.ID, "a")
	if ok, _ := s.AcquireSessionLease(ctx, cs.ID, "b", 50*time.Millisecond); !ok {
		t.Fatal("после release беседа свободна")
	}
	time.Sleep(100 * time.Millisecond)
	if ok, _ := s.AcquireSessionLease(ctx, cs.ID, "c", time.Minute); !ok {
		t.Fatal("истёкшая аренда должна освобождаться")
	}
	if _, err := s.AcquireSessionLease(ctx, "00000000-0000-0000-0000-000000000000", "a", time.Minute); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("нет беседы: %v", err)
	}
	// 10 претендентов одновременно — аренду получает ровно один
	var wg sync.WaitGroup
	var mu sync.Mutex
	won := 0
	_ = s.ReleaseSessionLease(ctx, cs.ID, "c")
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			if ok, _ := s.AcquireSessionLease(ctx, cs.ID, fmt.Sprint("w", i), time.Minute); ok {
				mu.Lock()
				won++
				mu.Unlock()
			}
		}(i)
	}
	wg.Wait()
	if won != 1 {
		t.Fatalf("аренду получили %d претендентов", won)
	}
}

// Календарь: записи студента с событиями и ссылка-подписка.
func TestIntegrationCalendar(t *testing.T) {
	s, ctx := needDB(t)
	u := newUser(t, s, ctx)
	ev := newEvent(t, s, ctx, 5, 48*time.Hour)
	if _, err := s.RegisterForEvent(ctx, ev, u, time.Now()); err != nil {
		t.Fatal(err)
	}
	items, err := s.ListUserCalendar(ctx, u)
	if err != nil || len(items) != 1 || items[0].Event.ID != ev || items[0].Status != "registered" || items[0].Event.Title == "" {
		t.Fatalf("календарь: %+v %v", items, err)
	}
	if err := s.SetCalendarFeed(ctx, u, "hash1"); err != nil {
		t.Fatal(err)
	}
	if id, err := s.CalendarFeedUser(ctx, "hash1"); err != nil || id != u {
		t.Fatalf("по ссылке: %s %v", id, err)
	}
	_ = s.SetCalendarFeed(ctx, u, "hash2")
	if _, err := s.CalendarFeedUser(ctx, "hash1"); !errors.Is(err, domain.ErrNotFound) {
		t.Fatal("старая ссылка должна перестать работать")
	}
	if ok, _ := s.DeleteCalendarFeed(ctx, u); !ok {
		t.Fatal("отключение")
	}
}

// Выгрузка данных без секретов и полное удаление аккаунта.
func TestIntegrationExportAndDelete(t *testing.T) {
	s, ctx := needDB(t)
	u := newUser(t, s, ctx)
	cs := &domain.ChatSession{UserID: u, Mode: "explore", Title: "x"}
	_ = s.CreateSession(ctx, cs)
	_ = s.AddMessage(ctx, &domain.ChatMessage{SessionID: cs.ID, Role: "user", Content: "привет"})
	_, _ = s.AddNotification(ctx, &domain.Notification{UserID: u, Kind: "weekly_digest", Title: "план"})
	_ = s.SetCalendarFeed(ctx, u, "secret-hash-"+u)
	if _, err := s.pool.Exec(ctx, `INSERT INTO llm_usage(user_id, provider, model, purpose) VALUES ($1,'mock','m','chat')`, u); err != nil {
		t.Fatal(err)
	}

	data, err := s.ExportUserData(ctx, u)
	if err != nil {
		t.Fatal(err)
	}
	all, _ := json.Marshal(data)
	for _, key := range []string{"account", "chat_messages", "notifications", "calendar_feed", "llm_usage"} {
		if string(data[key]) == "[]" {
			t.Errorf("в выгрузке пусто: %s", key)
		}
	}
	for _, secret := range []string{"password_hash", "secret-hash-", "token_hash", "code_hash"} {
		if strings.Contains(string(all), secret) {
			t.Errorf("в выгрузку попал секрет: %s", secret)
		}
	}

	if err := s.DeleteUser(ctx, u); err != nil {
		t.Fatal(err)
	}
	var left int
	_ = s.pool.QueryRow(ctx, `SELECT (SELECT count(*) FROM chat_sessions WHERE user_id=$1) + (SELECT count(*) FROM notifications WHERE user_id=$1)
		+ (SELECT count(*) FROM calendar_feeds WHERE user_id=$1) + (SELECT count(*) FROM llm_usage WHERE user_id=$1)`, u).Scan(&left)
	if left != 0 {
		t.Fatalf("после удаления осталось %d строк", left)
	}
	var anon int
	_ = s.pool.QueryRow(ctx, `SELECT count(*) FROM llm_usage WHERE user_id IS NULL AND purpose='chat'`).Scan(&anon)
	if anon == 0 {
		t.Fatal("статистика LLM должна сохраниться обезличенной")
	}
	if ok, _ := s.UserExists(ctx, u); ok {
		t.Fatal("пользователь удалён")
	}
	if err := s.DeleteUser(ctx, u); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("повторное удаление: %v", err)
	}
}

// Тренажёр собеседования: лимит в сутки, ответы, завершение, чужая попытка.
func TestIntegrationInterviews(t *testing.T) {
	s, ctx := needDB(t)
	u, other := newUser(t, s, ctx), newUser(t, s, ctx)
	qs := []map[string]any{{"n": 1}, {"n": 2}}
	iv, err := s.CreateInterview(ctx, u, "", "Аналитик", qs, 2)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateInterview(ctx, u, "", "Аналитик", qs, 2); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateInterview(ctx, u, "", "Аналитик", qs, 2); !errors.Is(err, domain.ErrRateLimited) {
		t.Fatalf("лимит в сутки: %v", err)
	}
	finish := func(iv *Interview) (any, error) {
		var m map[string]any
		_ = json.Unmarshal(iv.Answers, &m)
		if len(m) == 2 {
			return map[string]any{"score": 4}, nil
		}
		return nil, nil
	}
	if _, err := s.SaveInterviewAnswer(ctx, iv.ID, other, 1, "x", finish); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("чужая попытка: %v", err)
	}
	got, err := s.SaveInterviewAnswer(ctx, iv.ID, u, 1, map[string]string{"text": "первый"}, finish)
	if err != nil || got.Status != "started" {
		t.Fatalf("первый ответ: %v %+v", err, got)
	}
	got, _ = s.SaveInterviewAnswer(ctx, iv.ID, u, 1, map[string]string{"text": "переписал"}, finish)
	if !strings.Contains(string(got.Answers), "переписал") || strings.Contains(string(got.Answers), "первый") {
		t.Fatalf("повторный ответ заменяет прежний: %s", got.Answers)
	}
	got, _ = s.SaveInterviewAnswer(ctx, iv.ID, u, 2, map[string]string{"text": "второй"}, finish)
	if got.Status != "finished" || got.FinishedAt == nil || !strings.Contains(string(got.Summary), "score") {
		t.Fatalf("завершение: %+v", got)
	}
	if _, err := s.SaveInterviewAnswer(ctx, iv.ID, u, 1, "x", finish); !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("после завершения: %v", err)
	}
	if list, _ := s.ListInterviews(ctx, u); len(list) != 2 {
		t.Fatalf("список: %d", len(list))
	}
}

// Факты для сигналов риска собираются одним запросом; отметка куратора сохраняется.
func TestIntegrationRiskFacts(t *testing.T) {
	s, ctx := needDB(t)
	u := newUser(t, s, ctx)
	cur := newUser(t, s, ctx)
	tr := plan(u, "План", "proposed")
	if err := s.SaveTrajectory(ctx, &tr); err != nil {
		t.Fatal(err)
	}
	_ = s.UpdateTrajectoryStatus(ctx, tr.ID, "active")
	cs := &domain.ChatSession{UserID: u, Mode: "explore", Title: "x"}
	_ = s.CreateSession(ctx, cs)
	for i := 0; i < 3; i++ {
		_ = s.AddMessage(ctx, &domain.ChatMessage{SessionID: cs.ID, Role: "user", Content: "привет"})
	}
	_ = s.AddSafetyFlag(ctx, &domain.SafetyFlag{UserID: u, SessionID: cs.ID, Category: "distress", Excerpt: "…"})

	facts, err := s.RiskFacts(ctx, u)
	if err != nil || len(facts) != 1 {
		t.Fatalf("факты: %v %d", err, len(facts))
	}
	f := facts[0]
	if f.UserMessages != 3 || f.ActiveTraj != 1 || !f.EverAccepted || f.OpenFlags != 1 || f.FlagCategories[0] != "distress" ||
		time.Since(f.LastActivity) > time.Minute {
		t.Fatalf("факты: %+v", f)
	}
	trajs, err := s.ActiveTrajectoriesOf(ctx, []string{u})
	if err != nil || len(trajs[u]) != 1 || len(trajs[u][0].Steps) != 1 {
		t.Fatalf("активные траектории: %v %+v", err, trajs)
	}
	if err := s.AckRisk(ctx, u, cur, "позвонил", []string{"distress:high"}); err != nil {
		t.Fatal(err)
	}
	facts, _ = s.RiskFacts(ctx, u)
	if facts[0].AckedAt == nil || facts[0].AckNote != "позвонил" || facts[0].AckSignals[0] != "distress:high" {
		t.Fatalf("отметка: %+v", facts[0])
	}
}

// Оценки: последняя побеждает, траектория → её роль, шаг → курс шага, общий рейтинг по студентам.
func TestIntegrationRatings(t *testing.T) {
	s, ctx := needDB(t)
	u1, u2 := newUser(t, s, ctx), newUser(t, s, ctx)
	var roleID string
	if err := s.pool.QueryRow(ctx, `INSERT INTO job_roles(title, area, description, day_in_life, skills, tags, values, salary_from, salary_to, outlook, entry_level)
		VALUES ('Роль для оценок', 'x', '', '', '[]', '[]', '[]', 0, 0, '', '') RETURNING id`).Scan(&roleID); err != nil {
		t.Fatal(err)
	}
	courseID := "11111111-2222-3333-4444-" + fmt.Sprintf("%012d", time.Now().UnixNano()%1e12)
	tr := plan(u1, "План", "proposed")
	tr.RoleID = roleID
	tr.Steps[0].Kind, tr.Steps[0].RefID = domain.StepCourse, courseID
	if err := s.SaveTrajectory(ctx, &tr); err != nil {
		t.Fatal(err)
	}
	fb := func(u, typ, id string, r int) {
		t.Helper()
		scale, sign := "stars", 0 // так считает сервис: голос ±1, звёзды 1–2 / 3 / 4–5
		switch {
		case r == -1 || r == 1:
			scale, sign = "vote", r
		case r <= 2:
			sign = -1
		case r >= 4:
			sign = 1
		}
		if err := s.AddFeedback(ctx, &domain.Feedback{UserID: u, TargetType: typ, TargetID: id, Rating: r, Scale: scale, Sign: sign}); err != nil {
			t.Fatal(err)
		}
	}
	fb(u1, "role", roleID, 1)
	fb(u1, "role", roleID, -1) // передумал: действует последняя
	fb(u1, "trajectory", tr.ID, 5)
	fb(u1, "step", tr.Steps[0].ID, 2)
	fb(u2, "course", courseID, -1)
	fb(u2, "trajectory", tr.ID, -1) // чужая траектория — не учитывается
	fb(u2, "role", roleID, 3)       // нейтрально — не учитывается
	// база не принимает оценку вне шкалы
	if err := s.AddFeedback(ctx, &domain.Feedback{UserID: u2, TargetType: "role", TargetID: roleID, Rating: 3, Scale: "vote", Sign: 1}); err == nil {
		t.Fatal("голос 3 не должен сохраниться")
	}

	p1, err := s.RatingPrefs(ctx, u1)
	if err != nil {
		t.Fatal(err)
	}
	if p1.Roles[roleID] != -1 || p1.Plans[roleID] != 1 || p1.Courses[courseID] != -1 {
		t.Fatalf("личные оценки u1: %+v", p1)
	}
	p2, _ := s.RatingPrefs(ctx, u2)
	if len(p2.Plans) != 0 || len(p2.Roles) != 0 || p2.Courses[courseID] != -1 {
		t.Fatalf("личные оценки u2: %+v", p2)
	}
	all, err := s.CatalogRatings(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range all {
		if r.Kind == "course" && r.ID == courseID && (r.Dislikes != 2 || r.Likes != 0) {
			t.Fatalf("общий рейтинг курса: %+v", r)
		}
	}
}

func TestIntegrationOutcomes(t *testing.T) {
	s, ctx := needDB(t)
	u1, u2 := newUser(t, s, ctx), newUser(t, s, ctx)
	var roleID string
	if err := s.pool.QueryRow(ctx, `INSERT INTO job_roles(title, area, description, day_in_life, skills, tags, values, salary_from, salary_to, outlook, entry_level)
		VALUES ('Роль для итогов', 'x', '', '', '[]', '[]', '[]', 0, 0, '', '') RETURNING id`).Scan(&roleID); err != nil {
		t.Fatal(err)
	}
	// оба приняли траекторию к роли, итог есть только у первого
	var trID string
	for _, u := range []string{u1, u2} {
		tr := plan(u, "План", "proposed")
		tr.RoleID = roleID
		if err := s.SaveTrajectory(ctx, &tr); err != nil {
			t.Fatal(err)
		}
		if _, err := s.pool.Exec(ctx, `UPDATE trajectories SET status = 'active', started_at = now() - interval '30 days' WHERE id = $1`, tr.ID); err != nil {
			t.Fatal(err)
		}
		if u == u1 {
			trID = tr.ID
		}
	}
	o := &Outcome{UserID: u1, Kind: "internship", Company: "Альфа", Title: "Стажёр", RoleID: roleID, TrajectoryID: trID,
		HappenedOn: time.Now().AddDate(0, 0, -2)}
	if err := s.AddOutcome(ctx, o); err != nil {
		t.Fatal(err)
	}
	if o.ID == "" || o.RoleID != roleID {
		t.Fatalf("итог не сохранён: %+v", o)
	}
	if err := s.AddOutcome(ctx, &Outcome{UserID: u1, Kind: "promotion", HappenedOn: time.Now()}); err == nil {
		t.Fatal("неизвестный вид итога не должен сохраниться")
	}
	if err := s.DeleteOutcome(ctx, u2, o.ID); err != domain.ErrNotFound {
		t.Fatalf("чужой итог удалять нельзя: %v", err)
	}
	list, err := s.ListOutcomes(ctx, u1)
	if err != nil || len(list) != 1 {
		t.Fatalf("список: %v %v", list, err)
	}

	_, roles, err := s.OutcomeStats(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var got *OutcomeRoleStat
	for i := range roles {
		if roles[i].RoleID == roleID {
			got = &roles[i]
		}
	}
	if got == nil || got.Accepted != 2 || got.WithOutcome != 1 || got.SameRole != 1 || got.MedianDays == nil || *got.MedianDays < 25 {
		t.Fatalf("аналитика по роли: %+v", got)
	}

	// итог убирает сигналы «пропал» у трудоустроенного
	facts, err := s.RiskFacts(ctx, u1)
	if err != nil || len(facts) != 1 || !facts[0].HasJob {
		t.Fatalf("HasJob: %+v %v", facts, err)
	}
	if err := s.DeleteOutcome(ctx, u1, o.ID); err != nil {
		t.Fatal(err)
	}
}

func TestIntegrationStaleSteps(t *testing.T) {
	s, ctx := needDB(t)
	uid := newUser(t, s, ctx)
	var pastEv, futureEv, offCourse, okCourse, gone string
	q := func(sql string, dst *string) {
		t.Helper()
		if err := s.pool.QueryRow(ctx, sql).Scan(dst); err != nil {
			t.Fatal(err)
		}
	}
	q(`INSERT INTO events(title, starts_at) VALUES ('Прошла', now() - interval '2 days') RETURNING id`, &pastEv)
	q(`INSERT INTO events(title, starts_at) VALUES ('Будет', now() + interval '2 days') RETURNING id`, &futureEv)
	q(`INSERT INTO courses(title, is_active) VALUES ('Снят', false) RETURNING id`, &offCourse)
	q(`INSERT INTO courses(title) VALUES ('Идёт') RETURNING id`, &okCourse)
	q(`SELECT gen_random_uuid()::text`, &gone)
	tr := plan(uid, "Со старьём", "proposed")
	tr.Steps = []domain.TrajectoryStep{
		{Order: 1, Kind: domain.StepEvent, RefID: pastEv, Title: "Прошла", Skills: []string{"sql"}},
		{Order: 2, Kind: domain.StepEvent, RefID: futureEv, Title: "Будет"},
		{Order: 3, Kind: domain.StepCourse, RefID: offCourse, Title: "Снят"},
		{Order: 4, Kind: domain.StepCourse, RefID: okCourse, Title: "Идёт"},
		{Order: 5, Kind: domain.StepVacancy, RefID: gone, Title: "Удалена"},
		{Order: 6, Kind: domain.StepCourse, RefID: offCourse, Title: "Снят, но пройден", Status: "done"},
	}
	if err := s.SaveTrajectory(ctx, &tr); err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	list, err := s.StaleSteps(ctx, 1000)
	if err != nil {
		t.Fatal(err)
	}
	for _, x := range list {
		if x.TrajectoryID == tr.ID {
			got[x.Title] = x.Reason
		}
	}
	want := map[string]string{"Прошла": "past", "Снят": "inactive", "Удалена": "deleted"}
	if len(got) != len(want) {
		t.Fatalf("устаревшие шаги: %v", got)
	}
	for k, v := range want {
		if got[k] != v {
			t.Fatalf("%s: %q, want %q (%v)", k, got[k], v, got)
		}
	}
	age, err := s.CatalogAge(ctx, time.Now(), 60*24*time.Hour)
	if err != nil || age.EventsPast < 1 || age.CoursesInactive < 1 || age.EventsUpcoming < 1 {
		t.Fatalf("возраст каталога: %+v %v", age, err)
	}
	// замена: шаг 1 → будущее мероприятие; завершённый шаг заменить нельзя
	st := tr.Steps[0]
	st.RefID, st.Title, st.WeekFrom, st.WeekTo = futureEv, "Будет", 3, 3
	if err := s.ReplaceStepRef(ctx, &st); err != nil {
		t.Fatal(err)
	}
	done := tr.Steps[5]
	done.RefID = okCourse
	if err := s.ReplaceStepRef(ctx, &done); err != domain.ErrConflict {
		t.Fatalf("пройденный шаг не меняется: %v", err)
	}
	after, _ := s.GetTrajectory(ctx, tr.ID)
	if after.Steps[0].RefID != futureEv || after.Steps[0].WeekFrom != 3 || after.Steps[5].RefID != offCourse {
		t.Fatalf("после замены: %+v", after.Steps)
	}
}

func TestIntegrationSkillQuestions(t *testing.T) {
	s, ctx := needDB(t)
	author, reviewer := newUser(t, s, ctx), newUser(t, s, ctx)
	q := &SkillQuestion{Skill: "sql", Tier: 3, Topic: "Тема", Text: "Условие задачи достаточно длинное", Options: []string{"a", "b", "c", "d"},
		Explain: "Пояснение", Source: "manual", AuthorID: author}
	if err := s.AddSkillQuestion(ctx, q); err != nil {
		t.Fatal(err)
	}
	if q.Status != "draft" || q.ID == "" {
		t.Fatalf("черновик: %+v", q)
	}
	q.Text = "Исправленное условие задачи"
	if err := s.UpdateSkillQuestionDraft(ctx, q); err != nil || q.Text != "Исправленное условие задачи" {
		t.Fatalf("правка: %v %+v", err, q)
	}
	got, err := s.ReviewSkillQuestion(ctx, q.ID, "draft", "approved", reviewer, "")
	if err != nil || got.Status != "approved" || got.ReviewerID != reviewer || got.ReviewedAt == nil {
		t.Fatalf("одобрение: %v %+v", err, got)
	}
	if _, err := s.ReviewSkillQuestion(ctx, q.ID, "draft", "rejected", reviewer, "x"); err != domain.ErrConflict {
		t.Fatalf("повторное решение: %v", err)
	}
	if err := s.UpdateSkillQuestionDraft(ctx, q); err != domain.ErrConflict {
		t.Fatalf("правка одобренной: %v", err)
	}
	if _, err := s.ReviewSkillQuestion(ctx, "00000000-0000-0000-0000-000000000000", "draft", "approved", reviewer, ""); err != domain.ErrNotFound {
		t.Fatalf("нет задачи: %v", err)
	}
	list, err := s.ListSkillQuestions(ctx, "approved", "sql", 100)
	if err != nil || len(list) == 0 || list[0].Options[3] != "d" {
		t.Fatalf("список: %v %+v", err, list)
	}
	if _, err := s.pool.Exec(ctx, `UPDATE skill_questions SET tier = 7 WHERE id = $1`, q.ID); err == nil {
		t.Fatal("tier вне 2..4 должен отклоняться")
	}
}

func TestIntegrationCohorts(t *testing.T) {
	s, ctx := needDB(t)
	// будущие даты изолируют тест от пользователей других тестов
	msk := time.FixedZone("MSK", 3*3600)
	at := func(d string) time.Time {
		tm, err := time.ParseInLocation("2006-01-02 15:04", d, msk)
		if err != nil {
			t.Fatal(err)
		}
		return tm
	}
	u1, u2, u3 := newUser(t, s, ctx), newUser(t, s, ctx), newUser(t, s, ctx)
	for u, reg := range map[string]string{u1: "2030-01-08 10:00", u2: "2030-01-08 23:30", u3: "2030-01-16 12:00"} {
		if _, err := s.pool.Exec(ctx, `UPDATE users SET created_at = $2 WHERE id = $1`, u, at(reg)); err != nil {
			t.Fatal(err)
		}
	}
	act := func(u, when, kind string) {
		t.Helper()
		if _, err := s.pool.Exec(ctx, `INSERT INTO outcomes(user_id, kind, happened_on, created_at) VALUES ($1, $3, $2::date, $2)`, u, at(when), kind); err != nil {
			t.Fatal(err)
		}
	}
	act(u1, "2030-01-09 12:00", "interview")
	act(u1, "2030-01-15 12:00", "interview")
	act(u1, "2030-01-15 18:00", "interview")  // два действия на неделе — один активный
	act(u1, "2030-01-21 00:30", "internship") // понедельник по МСК (в UTC — ещё воскресенье)
	act(u2, "2030-01-10 12:00", "interview")
	act(u3, "2030-01-22 12:00", "interview")

	rows, err := s.Cohorts(ctx, at("2030-01-29 12:00"), 5)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 {
		t.Fatalf("когорты: %+v", rows)
	}
	a, b := rows[0], rows[1]
	if a.Week.Format("2006-01-02") != "2030-01-07" || a.Size != 2 || fmt.Sprint(a.Active) != "[2 1 1 0]" || a.Outcome != 1 {
		t.Fatalf("когорта A: %+v", a)
	}
	if b.Week.Format("2006-01-02") != "2030-01-14" || b.Size != 1 || fmt.Sprint(b.Active) != "[0 1 0]" || b.Outcome != 0 {
		t.Fatalf("когорта B: %+v", b)
	}
	wa, err := s.WeeklyActive(ctx, at("2030-01-29 12:00"), 5)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, w := range wa {
		got[w.Week.Format("2006-01-02")] = fmt.Sprintf("%d/%d/%d", w.Active, w.New, w.Returned)
	}
	want := map[string]string{"2030-01-07": "2/2/0", "2030-01-14": "1/0/1", "2030-01-21": "2/0/2"}
	for k, v := range want {
		if got[k] != v {
			t.Fatalf("активные по неделям: %v", got)
		}
	}
}

func TestIntegrationApplications(t *testing.T) {
	s, ctx := needDB(t)
	u1, u2 := newUser(t, s, ctx), newUser(t, s, ctx)
	var vacID string
	if err := s.pool.QueryRow(ctx, `SELECT id FROM vacancies LIMIT 1`).Scan(&vacID); err != nil {
		if err := s.pool.QueryRow(ctx, `INSERT INTO vacancies(title, company, level, description, skills, city, format)
			VALUES ('Стажёр', 'Тест', 'internship', '', '[]', '', 'online') RETURNING id`).Scan(&vacID); err != nil {
			t.Fatal(err)
		}
	}
	a := &Application{UserID: u1, VacancyID: vacID, Company: "Альфа", Title: "Стажёр", Kind: "internship", Status: "applied",
		History: []StatusChange{{Status: "applied", At: time.Now()}}}
	if err := s.AddApplication(ctx, a); err != nil {
		t.Fatal(err)
	}
	if a.ID == "" || len(a.History) != 1 || a.OutcomeKinds == nil {
		t.Fatalf("отклик не сохранён: %+v", a)
	}
	dup := &Application{UserID: u1, VacancyID: vacID, Company: "Альфа", Kind: "job", Status: "saved"}
	if err := s.AddApplication(ctx, dup); err == nil || !strings.Contains(err.Error(), "уже есть в трекере") {
		t.Fatalf("второй отклик на ту же вакансию: %v", err)
	}
	if _, err := s.UpdateApplication(ctx, u2, a.ID, func(*Application) error { return nil }); err != domain.ErrNotFound {
		t.Fatalf("чужой отклик менять нельзя: %v", err)
	}
	if err := s.DeleteApplication(ctx, u2, a.ID); err != domain.ErrNotFound {
		t.Fatalf("чужой отклик удалять нельзя: %v", err)
	}

	// смена статуса двигает status_changed_at, правка заметки — нет
	before := a.StatusChangedAt
	got, err := s.UpdateApplication(ctx, u1, a.ID, func(x *Application) error { x.Note = "написал рекрутеру"; return nil })
	if err != nil || !got.StatusChangedAt.Equal(before) || got.Note != "написал рекрутеру" {
		t.Fatalf("заметка: %+v %v", got, err)
	}
	got, err = s.UpdateApplication(ctx, u1, a.ID, func(x *Application) error {
		x.Status = "interview"
		x.History = append(x.History, StatusChange{Status: "interview", At: time.Now()})
		x.OutcomeKinds = []string{"interview"}
		return nil
	})
	if err != nil || !got.StatusChangedAt.After(before) || len(got.History) != 2 || len(got.OutcomeKinds) != 1 {
		t.Fatalf("статус: %+v %v", got, err)
	}

	// напоминания: шаг в ближайшие сутки и давний отклик без ответа
	soon := time.Now().Add(3 * time.Hour)
	if _, err := s.UpdateApplication(ctx, u1, a.ID, func(x *Application) error { x.NextStepAt = &soon; return nil }); err != nil {
		t.Fatal(err)
	}
	due, err := s.ApplicationsWithStepBetween(ctx, time.Now(), time.Now().Add(24*time.Hour))
	if err != nil || !hasApplication(due, a.ID) {
		t.Fatalf("шаг в ближайшие сутки: %v %v", due, err)
	}
	old := &Application{UserID: u2, Company: "Бета", Title: "Аналитик", Kind: "job", Status: "applied"}
	if err := s.AddApplication(ctx, old); err != nil {
		t.Fatal(err)
	}
	if _, err := s.pool.Exec(ctx, `UPDATE applications SET status_changed_at = now() - interval '12 days' WHERE id = $1`, old.ID); err != nil {
		t.Fatal(err)
	}
	waiting, err := s.ApplicationsWaiting(ctx, time.Now().Add(-10*24*time.Hour))
	if err != nil || !hasApplication(waiting, old.ID) || hasApplication(waiting, a.ID) {
		t.Fatalf("ожидающие ответа: %v %v", waiting, err)
	}
	// уже напомненный отклик не занимает окно выборки
	if _, err := s.AddNotification(ctx, &domain.Notification{UserID: u2, Kind: "application_followup", RefKind: "application",
		RefID: old.ID, Title: "x", DedupKey: "app_follow:it:" + old.ID}); err != nil {
		t.Fatal(err)
	}
	if waiting, _ := s.ApplicationsWaiting(ctx, time.Now().Add(-10*24*time.Hour)); hasApplication(waiting, old.ID) {
		t.Fatal("отклик с напоминанием снова в выборке")
	}
	// снятие отметки об итоге
	if _, err := s.UpdateApplication(ctx, u2, old.ID, func(x *Application) error { x.OutcomeKinds = []string{"interview", "offer"}; return nil }); err != nil {
		t.Fatal(err)
	}
	if err := s.UnclaimApplicationOutcome(ctx, old.ID, "offer"); err != nil {
		t.Fatal(err)
	}
	if list, _ := s.ListApplications(ctx, u2); len(list) == 0 || func() bool {
		for _, x := range list {
			if x.ID == old.ID {
				return len(x.OutcomeKinds) != 1 || x.OutcomeKinds[0] != "interview"
			}
		}
		return true
	}() {
		t.Fatal("отметка об итоге не снята")
	}

	st, companies, err := s.ApplicationStats(ctx)
	if err != nil || st.Applications < 2 || st.Interview < 1 || st.ViaPlatform < 1 || len(companies) == 0 {
		t.Fatalf("аналитика: %+v %v %v", st, companies, err)
	}
	data, err := s.ExportUserData(ctx, u1)
	if err != nil || !strings.Contains(string(data["applications"]), "написал рекрутеру") {
		t.Fatalf("выгрузка: %s %v", data["applications"], err)
	}
	for _, x := range []struct{ u, id string }{{u1, a.ID}, {u2, old.ID}} {
		if err := s.DeleteApplication(ctx, x.u, x.id); err != nil {
			t.Fatal(err)
		}
	}
}

func hasApplication(xs []Application, id string) bool {
	for _, x := range xs {
		if x.ID == id {
			return true
		}
	}
	return false
}

func TestIntegrationStaffNotes(t *testing.T) {
	s, ctx := needDB(t)
	student, curator := newUser(t, s, ctx), newUser(t, s, ctx)
	note := &StaffNote{StudentID: student, AuthorID: curator, Kind: "note", Body: "Хочет в аналитику, боится собеседований", Pinned: true}
	if err := s.AddStaffNote(ctx, note); err != nil {
		t.Fatal(err)
	}
	if note.ID == "" || note.StudentName == "" || note.AuthorName == "" {
		t.Fatalf("заметка без имён: %+v", note)
	}
	if err := s.AddStaffNote(ctx, &StaffNote{StudentID: student, Kind: "note", Body: "x", DueOn: &time.Time{}}); err == nil {
		t.Fatal("срок у заметки (не задачи) не должен сохраниться")
	}
	due := time.Now().AddDate(0, 0, -1)
	task := &StaffNote{StudentID: student, AuthorID: curator, Kind: "task", Body: "Позвонить после хакатона", AssigneeID: curator, DueOn: &due}
	if err := s.AddStaffNote(ctx, task); err != nil {
		t.Fatal(err)
	}
	list, err := s.StaffNotes(ctx, student)
	if err != nil || len(list) != 2 || list[0].ID != note.ID {
		t.Fatalf("закреплённая заметка первой: %+v %v", list, err)
	}
	dueList, err := s.StaffTasksDue(ctx, time.Now())
	if err != nil || len(dueList) == 0 {
		t.Fatalf("задачи со сроком: %v %v", dueList, err)
	}
	mine, err := s.StaffTasks(ctx, curator, "open", 10)
	if err != nil || len(mine) != 1 || mine[0].AssigneeName == "" {
		t.Fatalf("мои задачи: %+v %v", mine, err)
	}
	now := time.Now()
	got, err := s.UpdateStaffNote(ctx, task.ID, func(n *StaffNote) error { n.DoneAt, n.DoneBy = &now, curator; return nil })
	if err != nil || got.DoneAt == nil || got.DoneBy != curator {
		t.Fatalf("выполнение: %+v %v", got, err)
	}
	if open, _ := s.StaffTasks(ctx, curator, "open", 10); len(open) != 0 {
		t.Fatalf("выполненная задача не в открытых: %+v", open)
	}
	// удаление студента уносит его заметки
	if _, err := s.pool.Exec(ctx, `DELETE FROM users WHERE id = $1`, student); err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetStaffNote(ctx, note.ID); err != domain.ErrNotFound {
		t.Fatalf("заметки удалённого студента: %v", err)
	}
}

func TestIntegrationSegments(t *testing.T) {
	s, ctx := needDB(t)
	a, b := newUser(t, s, ctx), newUser(t, s, ctx)
	if _, err := s.pool.Exec(ctx, `UPDATE student_profiles p SET course_year = v.y, city = v.c, interests = v.i::jsonb
		FROM (VALUES ($1::uuid, 2, 'Томск', '["Робототехника"]'), ($2::uuid, 4, 'томск', '[]')) AS v(id, y, c, i) WHERE p.user_id = v.id`, a, b); err != nil {
		t.Fatal(err)
	}
	// b давно не появлялся: регистрация год назад, активности нет
	if _, err := s.pool.Exec(ctx, `UPDATE users SET created_at = now() - interval '365 days' WHERE id = $1`, b); err != nil {
		t.Fatal(err)
	}
	ids := func(seg Segment) map[string]bool {
		seg.StudentIDs = []string{a, b} // не задеваем студентов из других тестов
		ms, err := s.SegmentStudents(ctx, seg, 100)
		if err != nil {
			t.Fatal(err)
		}
		out := map[string]bool{}
		for _, m := range ms {
			out[m.ID] = true
		}
		return out
	}
	if got := ids(Segment{City: "ТОМСК"}); !got[a] || !got[b] {
		t.Fatalf("город без регистра: %v", got)
	}
	if got := ids(Segment{CourseYears: []int{4}}); got[a] || !got[b] {
		t.Fatalf("курс: %v", got)
	}
	if got := ids(Segment{Interests: []string{"робототехника"}}); !got[a] || got[b] {
		t.Fatalf("интересы: %v", got)
	}
	if got := ids(Segment{InactiveDays: 30}); got[a] || !got[b] {
		t.Fatalf("неактивные 30+ дней: %v", got)
	}
	no := false
	if got := ids(Segment{HasActivePlan: &no, Outcome: "none"}); !got[a] || !got[b] {
		t.Fatalf("без плана и итогов: %v", got)
	}
	bc := &Broadcast{Title: "Тест", Body: "Текст", Segment: []byte(`{"city":"Томск"}`)}
	if err := s.SendBroadcast(ctx, bc, []string{a, b}); err != nil || bc.ID == "" || bc.Recipients != 2 {
		t.Fatalf("рассылка: %+v %v", bc, err)
	}
	var n int
	if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM notifications WHERE ref_kind = 'broadcast' AND ref_id = $1`, bc.ID).Scan(&n); err != nil || n != 2 {
		t.Fatalf("уведомления рассылки: %d %v", n, err)
	}
}
