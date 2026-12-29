package automation

import (
	"testing"
	"time"
)

func TestIsoWeekday(t *testing.T) {
	cases := []struct {
		day  time.Time
		want int
	}{
		{time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC), 7}, // Sunday
		{time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC), 1}, // Monday
		{time.Date(2027, 1, 2, 12, 0, 0, 0, time.UTC), 6},   // Saturday
	}
	for _, tc := range cases {
		if got := isoWeekday(tc.day); got != tc.want {
			t.Fatalf("isoWeekday(%s) = %d, want %d", tc.day.Weekday(), got, tc.want)
		}
	}
}

func TestInTimeWindow(t *testing.T) {
	at := func(h, m int) time.Time {
		return time.Date(2026, 12, 28, h, m, 0, 0, time.UTC)
	}
	cases := []struct {
		name          string
		now           time.Time
		after, before string
		want          bool
	}{
		{"day before start", at(7, 59), "08:00", "17:00", false},
		{"day at start", at(8, 0), "08:00", "17:00", true},
		{"day middle", at(12, 30), "08:00", "17:00", true},
		{"day at end", at(17, 0), "08:00", "17:00", false},
		{"wrap before start", at(21, 59), "22:00", "06:00", false},
		{"wrap at start", at(22, 0), "22:00", "06:00", true},
		{"wrap midnight", at(0, 0), "22:00", "06:00", true},
		{"wrap before end", at(5, 59), "22:00", "06:00", true},
		{"wrap at end", at(6, 0), "22:00", "06:00", false},
		{"equal bounds", at(10, 0), "10:00", "10:00", false},
	}
	for _, tc := range cases {
		if got := inTimeWindow(tc.now, tc.after, tc.before); got != tc.want {
			t.Fatalf("%s: inTimeWindow = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestEvalOp(t *testing.T) {
	cases := []struct {
		name     string
		actual   any
		op       string
		expected any
		want     bool
	}{
		{"float eq int", float64(21), "eq", int(21), true},
		{"float neq int", float64(21), "neq", int(22), true},
		{"num gt", float64(25.5), "gt", 25, true},
		{"num gte equal", 25, "gte", float64(25), true},
		{"num lt", 19.9, "lt", 20, true},
		{"num lte false", 21, "lte", 20, false},
		{"bool eq", true, "eq", true, true},
		{"bool neq", false, "neq", true, true},
		{"bool rejects gt", true, "gt", false, false},
		{"string eq", "static", "eq", "static", true},
		{"string neq", "fade", "neq", "static", true},
		{"string rejects lt", "a", "lt", "b", false},
		{"nil actual", nil, "neq", true, false},
		{"type mismatch", "21", "eq", 21, false},
		{"uncomparable slice no panic", []int{1}, "eq", []int{1}, false},
	}
	for _, tc := range cases {
		if got := evalOp(tc.actual, tc.op, tc.expected); got != tc.want {
			t.Fatalf("%s: evalOp(%v, %q, %v) = %v, want %v", tc.name, tc.actual, tc.op, tc.expected, got, tc.want)
		}
	}
}
