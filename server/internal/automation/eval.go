package automation

import "time"

func isoWeekday(t time.Time) int {
	if t.Weekday() == time.Sunday {
		return 7
	}
	return int(t.Weekday())
}

func inTimeWindow(t time.Time, afterHHMM, beforeHHMM string) bool {
	afterMin, ok1 := parseClockMinutes(afterHHMM)
	beforeMin, ok2 := parseClockMinutes(beforeHHMM)
	if !ok1 || !ok2 || afterMin == beforeMin {
		return false
	}
	cur := t.Hour()*60 + t.Minute()
	if afterMin < beforeMin {
		return cur >= afterMin && cur < beforeMin
	}
	return cur >= afterMin || cur < beforeMin
}

func evalOp(actual any, op string, expected any) bool {
	if actual == nil || expected == nil {
		return false
	}
	if a, ok1 := toFloat64(actual); ok1 {
		b, ok2 := toFloat64(expected)
		if !ok2 {
			return false
		}
		switch op {
		case "eq":
			return a == b
		case "neq":
			return a != b
		case "gt":
			return a > b
		case "gte":
			return a >= b
		case "lt":
			return a < b
		case "lte":
			return a <= b
		default:
			return false
		}
	}
	if a, ok1 := actual.(bool); ok1 {
		b, ok2 := expected.(bool)
		if !ok2 {
			return false
		}
		switch op {
		case "eq":
			return a == b
		case "neq":
			return a != b
		default:
			return false
		}
	}
	if a, ok1 := actual.(string); ok1 {
		b, ok2 := expected.(string)
		if !ok2 {
			return false
		}
		switch op {
		case "eq":
			return a == b
		case "neq":
			return a != b
		default:
			return false
		}
	}
	return false
}

func toFloat64(v any) (float64, bool) {
	switch n := v.(type) {
	case float64:
		return n, true
	case float32:
		return float64(n), true
	case int:
		return float64(n), true
	case int64:
		return float64(n), true
	case int32:
		return float64(n), true
	default:
		return 0, false
	}
}
