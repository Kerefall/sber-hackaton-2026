// Команда loadtest — нагрузочный тест API: виртуальные студенты регистрируются, разговаривают
// с ассистентом, строят и смотрят траектории, открывают каталог и объяснения рекомендаций;
// по желанию параллельно работает сотрудник с аналитикой.
//
//	go run ./cmd/loadtest -base http://localhost:8080/api/v1 -users 50 -duration 60s
//	go run ./cmd/loadtest -users 100 -duration 2m -staff admin@pulse.local:admin12345 -out load.json
//
// Запускайте против стенда с LLM_PROVIDER=mock и поднятыми лимитами (CHAT_RATE_LIMIT, GENERATE_RATE_LIMIT,
// WRITE_RATE_LIMIT), иначе измерите лимиты, а не сервис. Боевую базу не используйте: тест создаёт пользователей.
// Выход с кодом 1, если доля ошибок выше -max-errors или p95 выше -max-p95.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"os"
	"os/signal"
	"sort"
	"strings"
	"sync"
	"time"
)

type sample struct {
	name   string
	dur    time.Duration
	status int
	err    bool
}

type recorder struct {
	mu      sync.Mutex
	samples []sample
}

func (r *recorder) add(s sample) {
	r.mu.Lock()
	r.samples = append(r.samples, s)
	r.mu.Unlock()
}

type client struct {
	base  string
	http  *http.Client
	rec   *recorder
	token string
}

// call выполняет запрос и записывает время; name — имя операции в отчёте (без идентификаторов).
func (c *client) call(ctx context.Context, name, method, path string, body any, out any) (int, error) {
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, rd)
	if err != nil {
		return 0, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	start := time.Now()
	resp, err := c.http.Do(req)
	if err != nil {
		if ctx.Err() == nil {
			c.rec.add(sample{name: name, dur: time.Since(start), err: true})
		}
		return 0, err
	}
	data, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	d := time.Since(start)
	c.rec.add(sample{name: name, dur: d, status: resp.StatusCode, err: resp.StatusCode >= 500 || resp.StatusCode == 429})
	if out != nil && resp.StatusCode < 300 {
		_ = json.Unmarshal(data, out)
	}
	return resp.StatusCode, nil
}

var phrases = []string{
	"Привет! Я учусь на третьем курсе, мне нравится работать с данными и таблицами.",
	"Знаю Excel и немного SQL, хочу развиваться в аналитике.",
	"Могу уделять учёбе часов 6 в неделю, лучше онлайн.",
	"Мне не очень нравится продавать и много говорить по телефону.",
	"Какие роли мне подходят?",
	"Расскажи подробнее про аналитика данных — что он делает в течение дня?",
	"А сколько обычно получают стажёры?",
	"Мне интересен дизайн интерфейсов, рисую в Figma.",
	"Хочу понять, чего мне не хватает до стажировки.",
	"Собери мне траектории",
}

type plan struct {
	ID     string `json:"id"`
	RoleID string `json:"role_id"`
	Steps  []struct {
		ID   string `json:"id"`
		Kind string `json:"kind"`
	} `json:"steps"`
}

// student — сценарий одного виртуального студента до конца теста.
func student(ctx context.Context, c *client, n int, think time.Duration) {
	rnd := rand.New(rand.NewPCG(uint64(n), uint64(time.Now().UnixNano())))
	email := fmt.Sprintf("load_%d_%d@loadtest.local", time.Now().UnixNano(), n)
	var auth struct {
		Token string `json:"token"`
	}
	if st, err := c.call(ctx, "auth/register", "POST", "/auth/register",
		map[string]string{"email": email, "password": "loadtest12345", "full_name": fmt.Sprintf("Нагрузка %d", n)}, &auth); err != nil || st >= 300 {
		return
	}
	c.token = auth.Token
	var ses struct {
		Session struct {
			ID string `json:"id"`
		} `json:"session"`
	}
	if st, _ := c.call(ctx, "sessions/create", "POST", "/sessions", map[string]string{"mode": "explore"}, &ses); st >= 300 {
		return
	}
	var plans []plan
	turns := 0
	for ctx.Err() == nil {
		switch r := rnd.IntN(100); {
		case r < 30 || turns < 3: // сначала студент рассказывает о себе
			c.call(ctx, "sessions/messages", "POST", "/sessions/"+ses.Session.ID+"/messages", map[string]string{"text": phrases[rnd.IntN(len(phrases))]}, nil)
			turns++
		case r < 36 || len(plans) == 0:
			var res struct {
				Trajectories []plan `json:"trajectories"`
			}
			if st, _ := c.call(ctx, "trajectories/generate", "POST", "/trajectories/generate", map[string]string{"session_id": ses.Session.ID}, &res); st < 300 {
				plans = res.Trajectories
			}
		case r < 48:
			c.call(ctx, "trajectories/list", "GET", "/trajectories", nil, nil)
		case r < 56:
			p := plans[rnd.IntN(len(plans))]
			c.call(ctx, "explain/role", "GET", "/explain/role/"+p.RoleID, nil, nil)
		case r < 62:
			p := plans[rnd.IntN(len(plans))]
			if len(p.Steps) > 0 {
				c.call(ctx, "explain/step", "GET", "/explain/step/"+p.Steps[rnd.IntN(len(p.Steps))].ID, nil, nil)
			}
		case r < 70:
			c.call(ctx, "catalog/courses", "GET", "/catalog/courses", nil, nil)
		case r < 76:
			c.call(ctx, "profile/matches", "GET", "/profile/matches", nil, nil)
		case r < 82:
			c.call(ctx, "me/digest", "GET", "/me/digest", nil, nil)
		case r < 88:
			c.call(ctx, "notifications", "GET", "/notifications", nil, nil)
		case r < 92:
			p := plans[rnd.IntN(len(plans))]
			c.call(ctx, "trajectories/stale", "GET", "/trajectories/"+p.ID+"/stale", nil, nil)
		case r < 96:
			c.call(ctx, "skill-checks", "GET", "/skill-checks", nil, nil)
		default:
			p := plans[rnd.IntN(len(plans))]
			if len(p.Steps) > 0 {
				c.call(ctx, "feedback", "POST", "/feedback", map[string]string{"target_type": "step", "target_id": p.Steps[0].ID, "vote": "like"}, nil)
			}
		}
		if think > 0 {
			select {
			case <-ctx.Done():
			case <-time.After(time.Duration(rnd.Int64N(int64(think) * 2))):
			}
		}
	}
}

// staffLoop — сотрудник смотрит аналитику, пока идёт нагрузка.
func staffLoop(ctx context.Context, c *client, creds string) {
	email, pass, _ := strings.Cut(creds, ":")
	var auth struct {
		Token string `json:"token"`
	}
	if st, err := c.call(ctx, "auth/login", "POST", "/auth/login", map[string]string{"email": email, "password": pass}, &auth); err != nil || st >= 300 {
		fmt.Fprintln(os.Stderr, "staff login failed:", st, err)
		return
	}
	c.token = auth.Token
	paths := []string{"/admin/analytics/overview", "/admin/analytics/funnel", "/admin/analytics/cohorts", "/admin/risks",
		"/admin/catalog/freshness", "/admin/analytics/outcomes", "/admin/analytics/ratings"}
	for i := 0; ctx.Err() == nil; i++ {
		p := paths[i%len(paths)]
		c.call(ctx, strings.TrimPrefix(p, "/"), "GET", p, nil, nil)
		select {
		case <-ctx.Done():
		case <-time.After(time.Second):
		}
	}
}

type opStat struct {
	Name   string  `json:"name"`
	Count  int     `json:"count"`
	Errors int     `json:"errors"`
	P50ms  float64 `json:"p50_ms"`
	P95ms  float64 `json:"p95_ms"`
	P99ms  float64 `json:"p99_ms"`
	MaxMs  float64 `json:"max_ms"`
	RPS    float64 `json:"rps"`
}

type report struct {
	Users      int         `json:"users"`
	Duration   string      `json:"duration"`
	Requests   int         `json:"requests"`
	Errors     int         `json:"errors"`
	ErrorRate  float64     `json:"error_rate"`
	RPS        float64     `json:"rps"`
	P95ms      float64     `json:"p95_ms"`
	Operations []opStat    `json:"operations"`
	Statuses   map[int]int `json:"statuses"`
}

func pct(ds []time.Duration, p float64) float64 {
	if len(ds) == 0 {
		return 0
	}
	i := int(float64(len(ds)-1) * p)
	return float64(ds[i].Microseconds()) / 1000
}

func summarize(samples []sample, users int, elapsed time.Duration) report {
	by := map[string][]sample{}
	var all []time.Duration
	rep := report{Users: users, Duration: elapsed.Round(time.Second).String(), Statuses: map[int]int{}}
	for _, s := range samples {
		by[s.name] = append(by[s.name], s)
		all = append(all, s.dur)
		rep.Requests++
		rep.Statuses[s.status]++
		if s.err {
			rep.Errors++
		}
	}
	sort.Slice(all, func(i, j int) bool { return all[i] < all[j] })
	rep.P95ms = pct(all, 0.95)
	secs := elapsed.Seconds()
	rep.RPS = float64(rep.Requests) / secs
	if rep.Requests > 0 {
		rep.ErrorRate = float64(rep.Errors) / float64(rep.Requests)
	}
	for name, ss := range by {
		ds := make([]time.Duration, len(ss))
		st := opStat{Name: name, Count: len(ss), RPS: float64(len(ss)) / secs}
		for i, s := range ss {
			ds[i] = s.dur
			if s.err {
				st.Errors++
			}
		}
		sort.Slice(ds, func(i, j int) bool { return ds[i] < ds[j] })
		st.P50ms, st.P95ms, st.P99ms, st.MaxMs = pct(ds, 0.5), pct(ds, 0.95), pct(ds, 0.99), pct(ds, 1)
		rep.Operations = append(rep.Operations, st)
	}
	sort.Slice(rep.Operations, func(i, j int) bool { return rep.Operations[i].P95ms > rep.Operations[j].P95ms })
	return rep
}

func main() {
	base := flag.String("base", "http://localhost:8080/api/v1", "адрес API")
	users := flag.Int("users", 30, "виртуальных студентов")
	duration := flag.Duration("duration", 60*time.Second, "длительность нагрузки")
	rampUp := flag.Duration("ramp", 5*time.Second, "за сколько подключить всех студентов")
	think := flag.Duration("think", 0, "средняя пауза студента между действиями (0 — без пауз, максимум нагрузки)")
	staff := flag.String("staff", "", "email:пароль сотрудника, который параллельно открывает аналитику")
	out := flag.String("out", "", "сохранить отчёт в JSON")
	maxErr := flag.Float64("max-errors", 0.01, "допустимая доля ошибок (5xx, 429, сетевые)")
	maxP95 := flag.Duration("max-p95", 0, "допустимый p95 по всем запросам (0 — не проверять)")
	flag.Parse()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	ctx, cancel := context.WithTimeout(ctx, *duration)
	defer cancel()

	rec := &recorder{}
	tr := &http.Transport{MaxIdleConns: *users * 2, MaxIdleConnsPerHost: *users * 2, IdleConnTimeout: 30 * time.Second}
	hc := &http.Client{Transport: tr, Timeout: 60 * time.Second}
	start := time.Now()
	var wg sync.WaitGroup
	if *staff != "" {
		wg.Add(1)
		go func() { defer wg.Done(); staffLoop(ctx, &client{base: *base, http: hc, rec: rec}, *staff) }()
	}
	for i := 0; i < *users; i++ {
		wg.Add(1)
		go func(n int) {
			defer wg.Done()
			select {
			case <-ctx.Done():
				return
			case <-time.After(time.Duration(int64(*rampUp) * int64(n) / int64(max(*users, 1)))):
			}
			student(ctx, &client{base: *base, http: hc, rec: rec}, n, *think)
		}(i)
	}
	wg.Wait()
	rep := summarize(rec.samples, *users, time.Since(start))

	fmt.Printf("Студентов: %d, длительность: %s, запросов: %d (%.1f в секунду), ошибок: %d (%.2f%%), p95: %.0f мс\n\n",
		rep.Users, rep.Duration, rep.Requests, rep.RPS, rep.Errors, rep.ErrorRate*100, rep.P95ms)
	fmt.Printf("%-28s %7s %6s %8s %8s %8s %8s\n", "операция", "запросы", "ошибки", "p50 мс", "p95 мс", "p99 мс", "макс мс")
	for _, o := range rep.Operations {
		fmt.Printf("%-28s %7d %6d %8.0f %8.0f %8.0f %8.0f\n", o.Name, o.Count, o.Errors, o.P50ms, o.P95ms, o.P99ms, o.MaxMs)
	}
	codes := make([]int, 0, len(rep.Statuses))
	for c := range rep.Statuses {
		codes = append(codes, c)
	}
	sort.Ints(codes)
	fmt.Print("\nкоды ответов:")
	for _, c := range codes {
		fmt.Printf(" %d×%d", c, rep.Statuses[c])
	}
	fmt.Println()
	if *out != "" {
		b, _ := json.MarshalIndent(rep, "", "  ")
		if err := os.WriteFile(*out, b, 0o644); err != nil {
			fmt.Fprintln(os.Stderr, err)
		}
	}
	failed := rep.ErrorRate > *maxErr || (*maxP95 > 0 && rep.P95ms > float64(maxP95.Milliseconds())) || rep.Requests == 0
	if failed {
		fmt.Println("НЕ ПРОЙДЕН: ошибок или задержки больше допустимого")
		os.Exit(1)
	}
}
