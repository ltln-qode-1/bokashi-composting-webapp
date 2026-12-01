package reminders

import (
	"testing"
	"time"
)

func ptr(s string) *string { return &s }

func utc(t *testing.T, v string) time.Time {
	t.Helper()
	ts, err := time.Parse(time.RFC3339, v)
	if err != nil {
		t.Fatal(err)
	}
	return ts
}

var night = Window{StartMinute: 22 * 60, EndMinute: 7 * 60}

func TestIsQuiet(t *testing.T) {
	cases := []struct {
		name  string
		now   string
		tz    *string
		w     Window
		quiet bool
		basis string
	}{
		{"before midnight inside", "2026-03-10T21:30:00Z", ptr("Europe/Berlin"), night, true, TimezoneBasisAccount},
		{"after midnight inside", "2026-03-10T03:00:00Z", ptr("Europe/Berlin"), night, true, TimezoneBasisAccount},
		{"daytime outside", "2026-03-10T12:00:00Z", ptr("Europe/Berlin"), night, false, TimezoneBasisAccount},
		{"end is exclusive", "2026-03-10T06:00:00Z", ptr("Europe/Berlin"), night, false, TimezoneBasisAccount},
		{"start is inclusive", "2026-03-10T21:00:00Z", ptr("Europe/Berlin"), night, true, TimezoneBasisAccount},
		{"same-day window", "2026-03-10T13:00:00Z", nil, Window{12 * 60, 14 * 60}, true, TimezoneBasisUTCFallback},
		{"empty window", "2026-03-10T13:00:00Z", nil, Window{600, 600}, false, TimezoneBasisUTCFallback},
		{"empty tz is fallback", "2026-03-10T23:00:00Z", ptr(""), night, true, TimezoneBasisUTCFallback},
		{"spring forward day uses wall clock", "2026-03-29T00:30:00Z", ptr("Europe/Berlin"), night, true, TimezoneBasisAccount},
		{"fall back repeated hour first", "2026-10-25T00:30:00Z", ptr("Europe/Berlin"), night, true, TimezoneBasisAccount},
		{"fall back repeated hour second", "2026-10-25T01:30:00Z", ptr("Europe/Berlin"), night, true, TimezoneBasisAccount},
		{"fall back after window", "2026-10-25T06:30:00Z", ptr("Europe/Berlin"), night, false, TimezoneBasisAccount},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, basis, err := IsQuiet(utc(t, c.now), c.tz, c.w)
			if err != nil {
				t.Fatal(err)
			}
			if got != c.quiet || basis != c.basis {
				t.Fatalf("got (%v, %s), want (%v, %s)", got, basis, c.quiet, c.basis)
			}
		})
	}
}

func TestDeferUntil(t *testing.T) {
	cases := []struct {
		name  string
		now   string
		tz    *string
		w     Window
		want  string
		basis string
	}{
		{"REM-34-01 Berlin across spring DST", "2026-03-29T20:30:00Z", ptr("Europe/Berlin"), night, "2026-03-30T05:00:00Z", TimezoneBasisAccount},
		{"after midnight defers same day", "2026-03-10T03:00:00Z", ptr("Europe/Berlin"), night, "2026-03-10T06:00:00Z", TimezoneBasisAccount},
		{"REM-34-02 window end inside spring gap", "2026-03-28T23:30:00Z", ptr("Europe/Berlin"), Window{22 * 60, 2*60 + 30}, "2026-03-29T01:00:00Z", TimezoneBasisAccount},
		{"REM-34-03 window end inside repeated hour uses first", "2026-10-24T23:30:00Z", ptr("Europe/Berlin"), Window{22 * 60, 2*60 + 30}, "2026-10-25T00:30:00Z", TimezoneBasisAccount},
		{"fall back night ends at 07:00 CET", "2026-10-24T20:30:00Z", ptr("Europe/Berlin"), night, "2026-10-25T06:00:00Z", TimezoneBasisAccount},
		{"REM-34-04 null tz uses UTC", "2026-03-10T23:00:00Z", nil, night, "2026-03-11T07:00:00Z", TimezoneBasisUTCFallback},
		{"outside window unchanged", "2026-03-10T12:00:00Z", ptr("Europe/Berlin"), night, "2026-03-10T12:00:00Z", TimezoneBasisAccount},
		{"REM-34-06 east-of-UTC zone crosses UTC date", "2026-03-10T15:00:00Z", ptr("Asia/Tokyo"), night, "2026-03-10T22:00:00Z", TimezoneBasisAccount},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, basis, err := DeferUntil(utc(t, c.now), c.tz, c.w)
			if err != nil {
				t.Fatal(err)
			}
			if !got.Equal(utc(t, c.want)) || basis != c.basis {
				t.Fatalf("got (%s, %s), want (%s, %s)", got.Format(time.RFC3339), basis, c.want, c.basis)
			}
		})
	}
}

func TestDeferUntilErrors(t *testing.T) {
	now := utc(t, "2026-03-10T23:00:00Z")
	if _, _, err := DeferUntil(now, ptr("Not/AZone"), night); err == nil {
		t.Fatal("expected error for unknown zone")
	}
	if _, _, err := DeferUntil(now, nil, Window{StartMinute: 0, EndMinute: 2000}); err == nil {
		t.Fatal("expected error for out-of-range window")
	}
}

func TestParseWindow(t *testing.T) {
	w, err := ParseWindow("22:00", "07:00")
	if err != nil || w != night {
		t.Fatalf("got %v, %v", w, err)
	}
	if _, err := ParseWindow("25:00", "07:00"); err == nil {
		t.Fatal("expected error for invalid clock")
	}
}
