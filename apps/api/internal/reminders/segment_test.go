package reminders

import "testing"

func TestClassify(t *testing.T) {
	cases := []struct {
		name string
		in   Inputs
		want Segment
	}{
		{"AN-15 aged 3 with 4 steps is new", Inputs{AgeDays: 3, DistinctStepsFirst14d: 4}, SegmentNew},
		{"AN-21 aged 8 with 3 steps is activated", Inputs{AgeDays: 8, DistinctStepsFirst14d: 3, SilentDays: 1}, SegmentActivated},
		{"AN-22 aged 8 with 2 steps is not activated", Inputs{AgeDays: 8, DistinctStepsFirst14d: 2, SilentDays: 1}, SegmentCurrent},
		{"AN-14 activated beats at_risk", Inputs{AgeDays: 40, DistinctStepsFirst14d: 3, SilentDays: 10}, SegmentActivated},
		{"AN-18 resurrected beats current", Inputs{AgeDays: 100, SilentDays: 2, PriorGapDays: 30}, SegmentResurrected},
		{"resurrected window expired", Inputs{AgeDays: 100, SilentDays: 15, PriorGapDays: 30}, SegmentAtRisk},
		{"AN-16 silent 10 is at_risk", Inputs{AgeDays: 60, SilentDays: 10}, SegmentAtRisk},
		{"AN-16 silent 30 is dormant", Inputs{AgeDays: 60, SilentDays: 30}, SegmentDormant},
		{"AN-16 silent 100 is churned", Inputs{AgeDays: 200, SilentDays: 100}, SegmentChurned},
		{"silent 2 is current", Inputs{AgeDays: 60, SilentDays: 2}, SegmentCurrent},
		{"boundary silent 21 at_risk", Inputs{AgeDays: 60, SilentDays: 21}, SegmentAtRisk},
		{"boundary silent 22 dormant", Inputs{AgeDays: 60, SilentDays: 22}, SegmentDormant},
		{"boundary silent 90 dormant", Inputs{AgeDays: 200, SilentDays: 90}, SegmentDormant},
		{"boundary silent 91 churned", Inputs{AgeDays: 200, SilentDays: 91}, SegmentChurned},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := Classify(tc.in); got != tc.want {
				t.Fatalf("Classify(%+v) = %s, want %s", tc.in, got, tc.want)
			}
		})
	}
}
