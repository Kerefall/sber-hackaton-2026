package main

import (
	"testing"
	"time"
)

func TestSummarize(t *testing.T) {
	var ss []sample
	for i := 1; i <= 100; i++ {
		ss = append(ss, sample{name: "a", dur: time.Duration(i) * time.Millisecond, status: 200})
	}
	ss = append(ss, sample{name: "b", dur: time.Second, status: 500, err: true}, sample{name: "b", dur: time.Second, status: 429, err: true})
	rep := summarize(ss, 3, 10*time.Second)
	if rep.Requests != 102 || rep.Errors != 2 || rep.Statuses[200] != 100 || rep.Statuses[429] != 1 {
		t.Fatalf("итоги: %+v", rep)
	}
	if rep.Operations[0].Name != "b" || rep.Operations[0].Errors != 2 {
		t.Fatalf("медленная операция должна быть первой: %+v", rep.Operations)
	}
	a := rep.Operations[1]
	if a.P50ms != 50 || a.P95ms != 95 || a.MaxMs != 100 || a.RPS != 10 {
		t.Fatalf("перцентили: %+v", a)
	}
}
