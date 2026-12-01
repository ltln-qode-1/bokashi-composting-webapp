// Package reminders holds the pure scheduling rules for learner reminders.
package reminders

import (
	"errors"
	"fmt"
	"time"
	_ "time/tzdata" // zone data must not depend on the host image
)

// Timezone bases recorded alongside a decision.
const (
	TimezoneBasisAccount     = "account"
	TimezoneBasisUTCFallback = "utc_fallback"
)

// MaxDeferDays bounds the forward search for a window end.
const MaxDeferDays = 8

// ErrNoWindow means no window end was found inside MaxDeferDays; the caller
// leaves the reminder pending and raises an alert.
var ErrNoWindow = errors.New("reminders: no quiet-window end within search horizon")

// Window is a daily quiet period in local wall-clock minutes after midnight.
// Start > End crosses midnight; Start == End is an empty window.
type Window struct {
	StartMinute int
	EndMinute   int
}

// ParseWindow builds a Window from "HH:MM" strings.
func ParseWindow(start, end string) (Window, error) {
	s, err := parseClock(start)
	if err != nil {
		return Window{}, err
	}
	e, err := parseClock(end)
	if err != nil {
		return Window{}, err
	}
	return Window{StartMinute: s, EndMinute: e}, nil
}

func parseClock(v string) (int, error) {
	t, err := time.Parse("15:04", v)
	if err != nil {
		return 0, fmt.Errorf("reminders: invalid clock %q: %w", v, err)
	}
	return t.Hour()*60 + t.Minute(), nil
}

func (w Window) valid() bool {
	return w.StartMinute >= 0 && w.StartMinute < 1440 && w.EndMinute >= 0 && w.EndMinute < 1440
}

func (w Window) contains(minute int) bool {
	switch {
	case w.StartMinute == w.EndMinute:
		return false
	case w.StartMinute < w.EndMinute:
		return minute >= w.StartMinute && minute < w.EndMinute
	default:
		return minute >= w.StartMinute || minute < w.EndMinute
	}
}

// resolveZone loads the account zone; a nil or empty name falls back to UTC.
func resolveZone(tz *string) (*time.Location, string, error) {
	if tz == nil || *tz == "" {
		return time.UTC, TimezoneBasisUTCFallback, nil
	}
	loc, err := time.LoadLocation(*tz)
	if err != nil {
		return nil, "", fmt.Errorf("reminders: load timezone %q: %w", *tz, err)
	}
	return loc, TimezoneBasisAccount, nil
}

// IsQuiet reports whether now falls inside the window on the account's local
// wall clock. It also returns the timezone basis used.
func IsQuiet(now time.Time, tz *string, w Window) (bool, string, error) {
	if !w.valid() {
		return false, "", errors.New("reminders: window out of range")
	}
	loc, basis, err := resolveZone(tz)
	if err != nil {
		return false, "", err
	}
	local := now.In(loc)
	return w.contains(local.Hour()*60 + local.Minute()), basis, nil
}

// DeferUntil returns the instant a reminder due at now may be sent. Outside
// the window it returns now unchanged; inside it returns the next window end.
// When the search horizon of MaxDeferDays passes without a window end, the
// error is ErrNoWindow.
func DeferUntil(now time.Time, tz *string, w Window) (time.Time, string, error) {
	quiet, basis, err := IsQuiet(now, tz, w)
	if err != nil {
		return time.Time{}, "", err
	}
	if !quiet {
		return now, basis, nil
	}
	loc, _, err := resolveZone(tz)
	if err != nil {
		return time.Time{}, "", err
	}
	local := now.In(loc)
	for i := 0; i <= MaxDeferDays; i++ {
		day := local.AddDate(0, 0, i)
		end := wallClockInstant(day.Year(), day.Month(), day.Day(), w.EndMinute, loc)
		if end.After(now) {
			return end.UTC(), basis, nil
		}
	}
	return time.Time{}, basis, ErrNoWindow
}

// wallClockInstant returns the earliest instant showing the given wall time.
// In a fall-back repeat, the first occurrence is used. In a spring-forward
// gap, where no instant shows it, the first instant after the gap is used.
func wallClockInstant(year int, month time.Month, day, minute int, loc *time.Location) time.Time {
	h, m := minute/60, minute%60
	base := time.Date(year, month, day, h, m, 0, 0, loc)
	for _, c := range []time.Time{base.Add(-time.Hour), base, base.Add(time.Hour)} {
		if c.Hour() == h && c.Minute() == m && c.Day() == day {
			return c
		}
	}
	// Gap: time.Date may land on either side of it, so pin to the transition.
	start, end := base.ZoneBounds()
	if base.Hour()*60+base.Minute() > minute {
		return start
	}
	return end
}
