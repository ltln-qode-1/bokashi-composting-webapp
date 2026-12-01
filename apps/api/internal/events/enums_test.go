package events

import "testing"

func TestValid(t *testing.T) {
	cases := []struct {
		typ, target string
		want        bool
	}{
		{"page_view", "", true},
		{"page_view", "Tab_1_Setup", false},
		{"switch_tab", "Tab_2_FAQ", true},
		{"switch_tab", "", false},
		{"view_3d_step", "3D_Setup_Layer3", true},
		{"view_3d_step", "FAQ_1_Smell", false},
		{"click_faq_3d", "FAQ_5_Disposal", true},
		{"step_complete", "3D_Setup_Layer2", true},
		{"step_complete", "FAQ_1_Smell", false},
		{"step_complete", "", false},
		{"faq_complete", "FAQ_3_Liquid", true},
		{"faq_complete", "3D_Setup_Layer1", false},
		{"checkin", "", true},
		{"checkin", "Tab_1_Setup", false},
		{"badge_earned", "", true},
		{"badge_earned", "FAQ_1_Smell", false},
		{"recommendation_shown", "", true},
		{"recommendation_shown", "FAQ_1_Smell", false},
		{"recommendation_clicked", "", true},
		{"recommendation_clicked", "Tab_1_Setup", false},
		{"nope", "", false},
	}
	for _, c := range cases {
		if got := Valid(c.typ, c.target); got != c.want {
			t.Errorf("Valid(%q, %q) = %v, want %v", c.typ, c.target, got, c.want)
		}
	}
	if len(EventTypes) != 10 || len(FeatureTargets) != 10 {
		t.Fatalf("got %d types / %d targets, want 10 / 10", len(EventTypes), len(FeatureTargets))
	}
}
