package partitions

import (
	"fmt"
	"regexp"
	"strconv"
	"time"
)

// Month is a calendar month; its partition range is [first instant, next
// month's first instant) in UTC.
type Month struct {
	Year  int
	Month time.Month
}

var (
	namePattern   = regexp.MustCompile(`^event_store_y(\d{4})m(\d{2})$`)
	legacyPattern = regexp.MustCompile(`^event_store_(\d{4})_(\d{2})$`)
)

// MonthOf returns the UTC month containing t.
func MonthOf(t time.Time) Month {
	u := t.UTC()
	return Month{u.Year(), u.Month()}
}

// AddMonths returns the month n months after m (n may be negative).
func (m Month) AddMonths(n int) Month {
	idx := m.Year*12 + int(m.Month) - 1 + n
	return Month{idx / 12, time.Month(idx%12 + 1)}
}

// Start is the inclusive lower bound, in UTC.
func (m Month) Start() time.Time {
	return time.Date(m.Year, m.Month, 1, 0, 0, 0, 0, time.UTC)
}

// End is the exclusive upper bound, in UTC.
func (m Month) End() time.Time { return m.AddMonths(1).Start() }

// Name is the partition table name, event_store_y<YYYY>m<MM>.
func (m Month) Name() string {
	return fmt.Sprintf("event_store_y%04dm%02d", m.Year, int(m.Month))
}

// ParseName reads the month out of a partition name. It accepts the current
// event_store_y<YYYY>m<MM> form and the event_store_<YYYY>_<MM> form the
// initial migration created. Any other name (a default partition, a
// hand-made table) is not ours and reports false.
func ParseName(name string) (Month, bool) {
	for _, re := range []*regexp.Regexp{namePattern, legacyPattern} {
		if g := re.FindStringSubmatch(name); g != nil {
			y, _ := strconv.Atoi(g[1])
			mo, _ := strconv.Atoi(g[2])
			if mo < 1 || mo > 12 {
				return Month{}, false
			}
			return Month{y, time.Month(mo)}, true
		}
	}
	return Month{}, false
}

// Wanted lists the months that must have a partition at now: the current
// month and the next ahead months.
func Wanted(now time.Time, ahead int) []Month {
	cur := MonthOf(now)
	out := make([]Month, 0, ahead+1)
	for i := 0; i <= ahead; i++ {
		out = append(out, cur.AddMonths(i))
	}
	return out
}

// Expired reports whether the whole range of m ended more than retention
// months before now: its end is at or before the start of the current month
// minus retention months.
func Expired(m Month, now time.Time, retentionMonths int) bool {
	cutoff := MonthOf(now).AddMonths(-retentionMonths).Start()
	return !m.End().After(cutoff)
}
