package ability

import (
	"errors"
	"strings"
	"testing"
)

var header = []string{"Название проекта", "Название теста", "PersonId", "Номер попытки", "Дата завершения попытки",
	"Статус попытки", "Набранный балл в попытке", "Максимальный балл", "Набранный процент в попытке"}

func row(test, person, attempt, date, status, score, max string) []string {
	return []string{"Психометрические тесты", test, person, attempt, date, status, score, max, ""}
}

func TestParse(t *testing.T) {
	rows := [][]string{
		header,
		row("Тест способностей. Логическая секция", "1", "1", "06-03-2026", "SUCCESS", "8", "10"),
		row("Тест способностей. Логическая секция", "2", "1", "", "IN_PROGRESS", "3", "10"),
		row("Тест способностей. Логическая секция", "-", "1", "", "SUCCESS", "5", "10"),
		row("Тест способностей. Логическая секция", "3", "2", "07-03-2026", "SUCCESS", "11", "10"),
		{},
	}
	res, rep, err := Parse(rows)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Test != Logic || rep.Rows != 4 || rep.Completed != 1 || rep.InProgress != 1 || rep.Invalid != 2 {
		t.Fatalf("report %+v", rep)
	}
	r := res[0]
	if r.PersonID != "1" || r.Score != 8 || r.Percent != 80 || r.CompletedAt.Day() != 6 || r.Attempt != 1 {
		t.Fatalf("result %+v", r)
	}
}

func TestParseColumnOrderAndErrors(t *testing.T) {
	// колонки в другом порядке, лишние колонки, заголовок не в первой строке
	rows := [][]string{
		{"Выгрузка"},
		{"Максимальный балл", "PersonId", "Статус попытки", "Набранный балл в попытке", "Название теста", "IP адрес"},
		{"12", "77", "SUCCESS", "9", "Тест способностей. Числовая секция", "-"},
	}
	res, rep, err := Parse(rows)
	if err != nil || len(res) != 1 || rep.Test != Numeric || res[0].Percent != 75 {
		t.Fatalf("res %+v rep %+v err %v", res, rep, err)
	}
	if _, _, err := Parse([][]string{{"PersonId", "Набранный балл в попытке"}}); !errors.Is(err, ErrFormat) {
		t.Fatalf("missing columns: %v", err)
	}
	_, rep, _ = Parse([][]string{header, row("Какой-то тест", "1", "1", "", "SUCCESS", "1", "2")})
	if rep.Invalid != 1 || len(rep.Errors) != 1 {
		t.Fatalf("unknown test: %+v", rep)
	}
}

func TestPercentileAndDescribe(t *testing.T) {
	if SampleSize(Logic) < 400 || SampleSize(Numeric) < 500 {
		t.Fatalf("norms: %d %d", SampleSize(Logic), SampleSize(Numeric))
	}
	lo, hi := Percentile(Logic, 2), Percentile(Logic, 10)
	if !(lo >= 0 && lo < 15 && hi > 85 && hi <= 100) {
		t.Fatalf("percentiles %v %v", lo, hi)
	}
	if Percentile("unknown", 5) != -1 {
		t.Fatal("no norms → -1")
	}
	d := Describe(Result{Test: Numeric, Score: 9, MaxScore: 12, Percent: 75})
	if !strings.HasPrefix(d, "Числовая секция: 9 из 12 (75%), выше, чем у ") {
		t.Fatalf("describe %q", d)
	}
	if Band(Result{Test: Logic, Score: 10, MaxScore: 10}) != "high" || Band(Result{Test: Logic, Score: 1, MaxScore: 10}) != "low" {
		t.Fatal("bands")
	}
}

func TestLatestAndDemand(t *testing.T) {
	l := Latest([]Result{{Test: Logic, Attempt: 1, Score: 3}, {Test: Logic, Attempt: 2, Score: 7}, {Test: Numeric, Attempt: 1, Score: 5}})
	if l[Logic].Score != 7 || l[Numeric].Score != 5 {
		t.Fatalf("latest %+v", l)
	}
	if len(Demand("data")) != 2 || len(Demand("it")) != 1 || Demand("design") != nil {
		t.Fatal("demand")
	}
}
