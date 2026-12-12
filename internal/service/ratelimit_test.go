package service

import (
	"testing"
	"time"
)

func TestRateLimiter(t *testing.T) {
	r := newRateLimiter(2, 50*time.Millisecond)
	if !r.Allow("a") || !r.Allow("a") || r.Allow("a") {
		t.Fatal("third hit in window must be rejected")
	}
	if !r.Allow("b") {
		t.Fatal("keys are independent")
	}
	time.Sleep(60 * time.Millisecond)
	if !r.Allow("a") {
		t.Fatal("window must expire")
	}
	r.hits["idle"] = []time.Time{time.Now().Add(-time.Hour)}
	r.Allow("idle")
	if len(r.hits["idle"]) != 1 {
		t.Fatal("expired hits must be dropped")
	}
}
