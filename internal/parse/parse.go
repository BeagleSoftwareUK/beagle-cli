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

// Dates are shown and typed the UK way, day first: 26/11/2026. The server's
// own form, 2026-11-26, is still accepted when typed and is what --json prints.
const (
	isoLayout = "2006-01-02"
	ukLayout  = "02/01/2006"
)

// Date accepts 26/11/2026, 2026-11-26, today, tomorrow and yesterday, in
// now's timezone, and returns the date as the server wants it (2026-11-26).
// 26/11 with no year means this year.
func Date(s string, now time.Time) (string, error) {
	s = strings.TrimSpace(s)
	switch strings.ToLower(s) {
	case "today":
		return now.Format(isoLayout), nil
	case "tomorrow":
		return now.AddDate(0, 0, 1).Format(isoLayout), nil
	case "yesterday":
		return now.AddDate(0, 0, -1).Format(isoLayout), nil
	}
	for _, layout := range []string{ukLayout, "2/1/2006", isoLayout} {
		if t, err := time.Parse(layout, s); err == nil {
			return t.Format(isoLayout), nil
		}
	}
	if t, err := time.Parse("2/1", s); err == nil {
		return time.Date(now.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC).Format(isoLayout), nil
	}
	return "", fmt.Errorf("%q is not a date; use DD/MM/YYYY, today, tomorrow or yesterday", s)
}

// ShowDate prints a date from the server (2026-11-26, or a timestamp that
// starts with one) as 26/11/2026. Anything else is returned as it is.
func ShowDate(s string) string {
	if len(s) >= len(isoLayout) {
		if t, err := time.Parse(isoLayout, s[:len(isoLayout)]); err == nil {
			return t.Format(ukLayout)
		}
	}
	return s
}

// ShowTime prints a timestamp from the server as a local date and time,
// 26/11/2026 14:05.
func ShowTime(s string) string {
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		return s
	}
	return t.Local().Format(ukLayout + " 15:04")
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
