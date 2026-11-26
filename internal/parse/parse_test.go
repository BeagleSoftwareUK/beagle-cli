package parse

import (
	"testing"
	"time"
)

func TestDateIsTypedDayFirstAndSentTheServersWay(t *testing.T) {
	now := time.Date(2026, 11, 26, 23, 30, 0, 0, time.UTC)
	for in, want := range map[string]string{
		"27/11/2026": "2026-11-27",
		"1/2/2027":   "2027-02-01", // the first of February, not the second of January
		"03/04/2026": "2026-04-03",
		"27/11":      "2026-11-27", // this year
		"2026-11-27": "2026-11-27", // the server's own form still works
		" today ":    "2026-11-26",
		"Tomorrow":   "2026-11-27",
		"yesterday":  "2026-11-25",
	} {
		if got, err := Date(in, now); err != nil || got != want {
			t.Errorf("Date(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	// Month first is not accepted, nor a day that does not exist.
	for _, bad := range []string{"11/27/2026", "31/02/2026", "27-11-2026", "soon", ""} {
		if got, err := Date(bad, now); err == nil {
			t.Errorf("Date(%q) = %q, want an error", bad, got)
		}
	}
}

func TestDatesAreShownDayFirst(t *testing.T) {
	for in, want := range map[string]string{
		"2026-11-05":           "05/11/2026",
		"2026-11-05T09:30:00Z": "05/11/2026",
		"":                     "",
		"next week":            "next week",
	} {
		if got := ShowDate(in); got != want {
			t.Errorf("ShowDate(%q) = %q, want %q", in, got, want)
		}
	}
	stamp := time.Date(2026, 11, 5, 14, 5, 0, 0, time.Local).Format(time.RFC3339)
	if got := ShowTime(stamp); got != "05/11/2026 14:05" {
		t.Errorf("ShowTime = %q", got)
	}
}
