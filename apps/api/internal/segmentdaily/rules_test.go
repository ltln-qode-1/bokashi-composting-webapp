package segmentdaily

import "testing"

func TestClassify(t *testing.T) {
	cases := []struct {
		name, last, today, want string
	}{
		{"same day", "2026-03-10", "2026-03-10", SegmentEngaged},
		{"edge engaged", "2026-03-03", "2026-03-10", SegmentEngaged},
		{"first at risk", "2026-03-02", "2026-03-10", SegmentAtRisk},
		{"edge at risk", "2026-02-08", "2026-03-10", SegmentAtRisk},
		{"first dormant", "2026-02-07", "2026-03-10", SegmentDormant},
		{"no activity", "", "2026-03-10", SegmentDormant},
		{"bad last day", "x", "2026-03-10", SegmentDormant},
		{"future clamps", "2026-03-12", "2026-03-10", SegmentEngaged},
		{"across month and year", "2025-12-31", "2026-01-05", SegmentEngaged},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := Classify(c.last, c.today); got != c.want {
				t.Fatalf("Classify(%q, %q) = %q, want %q", c.last, c.today, got, c.want)
			}
		})
	}
}
