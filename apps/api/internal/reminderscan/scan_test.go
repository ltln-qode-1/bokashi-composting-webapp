package reminderscan_test

import (
	"testing"
	"time"

	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/reminderscan"
)

func TestNextTick(t *testing.T) {
	cases := []struct {
		now   string
		every time.Duration
		want  string
	}{
		{"2026-12-02T10:07:30Z", reminderscan.IncompleteStepInterval, "2026-12-02T10:15:00Z"},
		{"2026-12-02T10:15:00Z", reminderscan.IncompleteStepInterval, "2026-12-02T10:30:00Z"},
		{"2026-12-02T23:50:00Z", reminderscan.InactivityInterval, "2026-12-03T00:00:00Z"},
		{"2026-12-02T10:00:00+07:00", reminderscan.InactivityInterval, "2026-12-02T04:00:00Z"},
	}
	for _, c := range cases {
		now, _ := time.Parse(time.RFC3339, c.now)
		if got := reminderscan.NextTick(now, c.every).Format(time.RFC3339); got != c.want {
			t.Errorf("NextTick(%s, %v) = %s, want %s", c.now, c.every, got, c.want)
		}
	}
}
