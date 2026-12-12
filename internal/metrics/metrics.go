// Package metrics — минимальный экспортёр метрик в текстовом формате Prometheus без внешних зависимостей:
// счётчики и гистограммы с метками, плюс снимки (gauges), которые вычисляются в момент запроса /metrics.
package metrics

import (
	"fmt"
	"io"
	"math"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// DefaultBuckets — границы гистограмм длительности (секунды): от быстрых API-ответов до ответа LLM.
var DefaultBuckets = []float64{0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30, 60}

type Registry struct {
	mu     sync.Mutex
	order  []string
	series map[string]*family
	gauges []gaugeFunc
	start  time.Time
}

type family struct {
	name, help, kind string
	labels           []string
	buckets          []float64
	values           map[string]*value
}

type value struct {
	labels  []string
	count   float64 // для счётчика — значение
	sum     float64
	buckets []uint64
}

type gaugeFunc struct {
	name, help string
	fn         func() float64
}

func NewRegistry() *Registry {
	return &Registry{series: map[string]*family{}, start: time.Now()}
}

// Default — общий реестр процесса.
var Default = NewRegistry()

type Counter struct {
	r *Registry
	f *family
}

type Histogram struct {
	r *Registry
	f *family
}

func (r *Registry) family(name, help, kind string, labels []string, buckets []float64) *family {
	r.mu.Lock()
	defer r.mu.Unlock()
	if f, ok := r.series[name]; ok {
		return f
	}
	f := &family{name: name, help: help, kind: kind, labels: labels, buckets: buckets, values: map[string]*value{}}
	r.series[name] = f
	r.order = append(r.order, name)
	return f
}

func (r *Registry) Counter(name, help string, labels ...string) *Counter {
	return &Counter{r: r, f: r.family(name, help, "counter", labels, nil)}
}

func (r *Registry) Histogram(name, help string, buckets []float64, labels ...string) *Histogram {
	if buckets == nil {
		buckets = DefaultBuckets
	}
	return &Histogram{r: r, f: r.family(name, help, "histogram", labels, buckets)}
}

// Gauge регистрирует значение, которое вычисляется при каждом опросе /metrics.
func (r *Registry) Gauge(name, help string, fn func() float64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.gauges = append(r.gauges, gaugeFunc{name: name, help: help, fn: fn})
}

func (r *Registry) get(f *family, lv []string) *value {
	if len(lv) != len(f.labels) {
		panic(fmt.Sprintf("metrics: %s ожидает %d меток, передано %d", f.name, len(f.labels), len(lv)))
	}
	key := strings.Join(lv, "\xff")
	v, ok := f.values[key]
	if !ok {
		v = &value{labels: append([]string(nil), lv...)}
		if f.kind == "histogram" {
			v.buckets = make([]uint64, len(f.buckets))
		}
		f.values[key] = v
	}
	return v
}

func (c *Counter) Add(n float64, labels ...string) {
	if c == nil || n < 0 {
		return
	}
	c.r.mu.Lock()
	c.r.get(c.f, labels).count += n
	c.r.mu.Unlock()
}

func (c *Counter) Inc(labels ...string) { c.Add(1, labels...) }

func (h *Histogram) Observe(v float64, labels ...string) {
	if h == nil || math.IsNaN(v) {
		return
	}
	h.r.mu.Lock()
	defer h.r.mu.Unlock()
	val := h.r.get(h.f, labels)
	val.count++
	val.sum += v
	for i, b := range h.f.buckets {
		if v <= b {
			val.buckets[i]++
		}
	}
}

func (h *Histogram) Since(start time.Time, labels ...string) {
	h.Observe(time.Since(start).Seconds(), labels...)
}

// WriteTo выводит все метрики в текстовом формате Prometheus 0.0.4.
func (r *Registry) WriteTo(w io.Writer) (int64, error) {
	var b strings.Builder
	r.mu.Lock()
	for _, name := range r.order {
		f := r.series[name]
		fmt.Fprintf(&b, "# HELP %s %s\n# TYPE %s %s\n", f.name, f.help, f.name, f.kind)
		keys := make([]string, 0, len(f.values))
		for k := range f.values {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			v := f.values[k]
			if f.kind == "counter" {
				fmt.Fprintf(&b, "%s%s %s\n", f.name, labelStr(f.labels, v.labels, "", ""), num(v.count))
				continue
			}
			for i, bound := range f.buckets {
				fmt.Fprintf(&b, "%s_bucket%s %d\n", f.name, labelStr(f.labels, v.labels, "le", num(bound)), v.buckets[i])
			}
			fmt.Fprintf(&b, "%s_bucket%s %s\n", f.name, labelStr(f.labels, v.labels, "le", "+Inf"), num(v.count))
			fmt.Fprintf(&b, "%s_sum%s %s\n", f.name, labelStr(f.labels, v.labels, "", ""), num(v.sum))
			fmt.Fprintf(&b, "%s_count%s %s\n", f.name, labelStr(f.labels, v.labels, "", ""), num(v.count))
		}
	}
	gauges := append([]gaugeFunc(nil), r.gauges...)
	start := r.start
	r.mu.Unlock()

	// значения снимков вычисляем без блокировки реестра: функция может сама ходить в пул БД
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	builtin := []gaugeFunc{
		{"process_uptime_seconds", "Время работы процесса.", func() float64 { return time.Since(start).Seconds() }},
		{"go_goroutines", "Число горутин.", func() float64 { return float64(runtime.NumGoroutine()) }},
		{"go_memstats_heap_alloc_bytes", "Занятая куча.", func() float64 { return float64(ms.HeapAlloc) }},
		{"go_gc_cycles_total", "Завершённые циклы сборки мусора.", func() float64 { return float64(ms.NumGC) }},
	}
	for _, g := range append(builtin, gauges...) {
		kind := "gauge"
		if strings.HasSuffix(g.name, "_total") {
			kind = "counter"
		}
		fmt.Fprintf(&b, "# HELP %s %s\n# TYPE %s %s\n%s %s\n", g.name, g.help, g.name, kind, g.name, num(g.fn()))
	}
	n, err := io.WriteString(w, b.String())
	return int64(n), err
}

func labelStr(names, values []string, extraName, extraValue string) string {
	if len(names) == 0 && extraName == "" {
		return ""
	}
	parts := make([]string, 0, len(names)+1)
	for i, n := range names {
		parts = append(parts, n+`="`+escape(values[i])+`"`)
	}
	if extraName != "" {
		parts = append(parts, extraName+`="`+extraValue+`"`)
	}
	return "{" + strings.Join(parts, ",") + "}"
}

func escape(s string) string {
	return strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`).Replace(s)
}

func num(f float64) string {
	if math.IsInf(f, 1) {
		return "+Inf"
	}
	return strconv.FormatFloat(f, 'g', -1, 64)
}
