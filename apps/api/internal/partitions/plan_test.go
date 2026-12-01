package partitions

import (
	"testing"
	"time"
)

func TestMonthArithmetic(t *testing.T) {
	cases := []struct {
		name  string
		from  Month
		n     int
		want  Month
		start string
		end   string
	}{
		{"same year", Month{2026, time.March}, 1, Month{2026, time.April}, "2026-04-01", "2026-05-01"},
		{"december rolls the year", Month{2026, time.November}, 2, Month{2027, time.January}, "2027-01-01", "2027-02-01"},
		{"december end bound", Month{2026, time.December}, 0, Month{2026, time.December}, "2026-12-01", "2027-01-01"},
		{"back over the year boundary", Month{2026, time.January}, -13, Month{2024, time.December}, "2024-12-01", "2025-01-01"},
	}
	for _, c := range cases {
		got := c.from.AddMonths(c.n)
		if got != c.want {
			t.Errorf("%s: got %v, want %v", c.name, got, c.want)
		}
		if s := got.Start().Format("2006-01-02"); s != c.start {
			t.Errorf("%s: start %s, want %s", c.name, s, c.start)
		}
		if e := got.End().Format("2006-01-02"); e != c.end {
			t.Errorf("%s: end %s, want %s", c.name, e, c.end)
		}
	}
}

func TestMonthOfUsesUTC(t *testing.T) {
	plus7 := time.FixedZone("UTC+7", 7*3600)
	// 2026-02-01 03:00 in UTC+7 is still January in UTC.
	if got := MonthOf(time.Date(2026, 2, 1, 3, 0, 0, 0, plus7)); got != (Month{2026, time.January}) {
		t.Errorf("got %v", got)
	}
}

func TestNameAndParse(t *testing.T) {
	if got := (Month{2027, time.January}).Name(); got != "event_store_y2027m01" {
		t.Errorf("name %s", got)
	}
	cases := []struct {
		name string
		want Month
		ok   bool
	}{
		{"event_store_y2026m12", Month{2026, time.December}, true},
		{"event_store_2026_03", Month{2026, time.March}, true},
		{"event_store_default", Month{}, false},
		{"event_store_y2026m13", Month{}, false},
		{"event_store_y2026m00", Month{}, false},
		{"other_y2026m01", Month{}, false},
	}
	for _, c := range cases {
		got, ok := ParseName(c.name)
		if ok != c.ok || got != c.want {
			t.Errorf("%s: got %v %v, want %v %v", c.name, got, ok, c.want, c.ok)
		}
	}
}

func TestWanted(t *testing.T) {
	now := time.Date(2026, 11, 30, 23, 59, 59, 0, time.UTC)
	got := Wanted(now, 2)
	want := []Month{{2026, time.November}, {2026, time.December}, {2027, time.January}}
	if len(got) != len(want) {
		t.Fatalf("got %v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("[%d] got %v, want %v", i, got[i], want[i])
		}
	}
}

func TestExpired(t *testing.T) {
	now := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	cases := []struct {
		name string
		m    Month
		want bool
	}{
		{"ended exactly 13 months ago", Month{2025, time.October}, true},
		{"ended 12 months ago", Month{2025, time.November}, false},
		{"older year", Month{2024, time.June}, true},
		{"current month", Month{2026, time.December}, false},
		{"future month", Month{2027, time.January}, false},
	}
	for _, c := range cases {
		if got := Expired(c.m, now, 13); got != c.want {
			t.Errorf("%s: got %v, want %v", c.name, got, c.want)
		}
	}
	if Expired(Month{2025, time.November}, time.Date(2026, 12, 31, 23, 59, 59, 0, time.UTC), 13) {
		t.Error("2025-11 expired too early")
	}
	if !Expired(Month{2025, time.November}, time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC), 13) {
		t.Error("2025-11 should expire on 2027-01-01")
	}
}
