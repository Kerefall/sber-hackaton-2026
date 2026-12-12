package metrics

import (
	"strings"
	"testing"
)

func TestExposition(t *testing.T) {
	r := NewRegistry()
	c := r.Counter("t_requests_total", "Запросы.", "route", "status")
	c.Inc("GET /x", "200")
	c.Add(2, "GET /x", "200")
	c.Inc(`GET /"q"`, "500")
	h := r.Histogram("t_duration_seconds", "Длительность.", []float64{0.1, 1}, "route")
	h.Observe(0.05, "a")
	h.Observe(0.5, "a")
	h.Observe(5, "a")
	r.Gauge("t_pool_conns", "Соединения.", func() float64 { return 7 })

	var b strings.Builder
	if _, err := r.WriteTo(&b); err != nil {
		t.Fatal(err)
	}
	out := b.String()
	for _, want := range []string{
		"# TYPE t_requests_total counter",
		`t_requests_total{route="GET /x",status="200"} 3`,
		`t_requests_total{route="GET /\"q\"",status="500"} 1`,
		`t_duration_seconds_bucket{route="a",le="0.1"} 1`,
		`t_duration_seconds_bucket{route="a",le="1"} 2`,
		`t_duration_seconds_bucket{route="a",le="+Inf"} 3`,
		`t_duration_seconds_sum{route="a"} 5.55`,
		`t_duration_seconds_count{route="a"} 3`,
		"t_pool_conns 7",
		"go_goroutines ",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("no %q in:\n%s", want, out)
		}
	}
}

func TestLabelCountMismatchPanics(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Error("expected panic")
		}
	}()
	NewRegistry().Counter("x_total", "x", "a").Inc()
}
