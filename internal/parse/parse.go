// Package parse reads the dates and durations people type, for the commands
// and the TUI alike.
package parse

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Date accepts YYYY-MM-DD, today, tomorrow and yesterday, in now's timezone.
func Date(s string, now time.Time) (string, error) {
	const layout = "2006-01-02"
	s = strings.TrimSpace(s)
	switch strings.ToLower(s) {
	case "today":
		return now.Format(layout), nil
	case "tomorrow":
		return now.AddDate(0, 0, 1).Format(layout), nil
	case "yesterday":
		return now.AddDate(0, 0, -1).Format(layout), nil
	}
	if _, err := time.Parse(layout, s); err != nil {
		return "", fmt.Errorf("%q is not a date; use YYYY-MM-DD, today, tomorrow or yesterday", s)
	}
	return s, nil
}

var durationPattern = regexp.MustCompile(`^(?:(\d+(?:\.\d+)?)h)?(?:(\d+)m)?$`)

// Minutes accepts 90, 45m, 2h, 1h30m and 1.5h.
func Minutes(s string) (int, error) {
	s = strings.TrimSpace(s)
	bad := fmt.Errorf("%q is not a duration; use minutes (90) or hours and minutes (1h30m, 1.5h)", s)
	if n, err := strconv.Atoi(s); err == nil {
		if n <= 0 {
			return 0, bad
		}
		return n, nil
	}
	m := durationPattern.FindStringSubmatch(strings.ToLower(s))
	if m == nil || (m[1] == "" && m[2] == "") {
		return 0, bad
	}
	total := 0.0
	if m[1] != "" {
		hours, _ := strconv.ParseFloat(m[1], 64)
		total += hours * 60
	}
	if m[2] != "" {
		minutes, _ := strconv.Atoi(m[2])
		total += float64(minutes)
	}
	if total < 1 {
		return 0, bad
	}
	return int(total + 0.5), nil
}

// FormatMinutes prints a duration as 45m, 2h or 1h30m.
func FormatMinutes(m int) string {
	switch {
	case m < 60:
		return fmt.Sprintf("%dm", m)
	case m%60 == 0:
		return fmt.Sprintf("%dh", m/60)
	default:
		return fmt.Sprintf("%dh%02dm", m/60, m%60)
	}
}
