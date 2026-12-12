package service

import (
	"testing"

	"github.com/pulse/career-assistant/internal/storage"
)

func TestWeightedRetention(t *testing.T) {
	cs := []storage.CohortRow{
		{Size: 10, Active: []int{10, 4, 3, 2, 2, 1}}, // неделя 4 завершена
		{Size: 10, Active: []int{9, 6, 5}},           // неделя 1 завершена, 2 — текущая
		{Size: 5, Active: []int{5}},                  // ещё идёт неделя регистрации
	}
	if r := weightedRetention(cs, 1); r == nil || *r != 0.5 {
		t.Fatalf("W1: %v", r)
	}
	if r := weightedRetention(cs, 4); r == nil || *r != 0.2 {
		t.Fatalf("W4: %v", r)
	}
	if r := weightedRetention(cs, 8); r != nil {
		t.Fatalf("W8 без данных: %v", *r)
	}
}
