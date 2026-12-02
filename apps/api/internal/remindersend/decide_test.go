package remindersend

import (
	"strings"
	"testing"

	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/novusync"
	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/reminders"
)

func TestCapReached(t *testing.T) {
	for n, want := range map[int]bool{0: false, 1: false, 2: true, 3: true} {
		if CapReached(n) != want {
			t.Fatalf("CapReached(%d) = %v", n, !want)
		}
	}
}

func TestStopReached(t *testing.T) {
	for n, want := range map[int]bool{0: false, 2: false, 3: true, 4: true} {
		if StopReached(n) != want {
			t.Fatalf("StopReached(%d) = %v", n, !want)
		}
	}
}

func TestChooseChannel(t *testing.T) {
	on := reminders.DefaultPrefs()
	off := reminders.DefaultPrefs()
	off.NotificationsEnabled = false
	pushOff := reminders.DefaultPrefs()
	pushOff.Preferences = []reminders.PrefRow{{Category: "inactivity", Channel: "push", Enabled: false}}
	allOff := reminders.DefaultPrefs()
	allOff.Preferences = []reminders.PrefRow{
		{Category: "inactivity", Channel: "push", Enabled: false},
		{Category: "inactivity", Channel: "in_app", Enabled: false},
	}
	cases := []struct {
		name      string
		p         reminders.Prefs
		preferred string
		pushOK    bool
		emailOK   bool
		want      string
	}{
		{"push with consent", on, "push", true, false, novusync.ChannelPush},
		{"push without consent falls back in-app", on, "push", false, false, novusync.ChannelInApp},
		{"push switched off falls back in-app", pushOff, "push", true, false, novusync.ChannelInApp},
		{"master off", off, "push", true, true, novusync.ChannelSkippedConsent},
		{"everything off", allOff, "push", true, true, novusync.ChannelSkippedConsent},
		{"in-app preferred", on, "in_app", true, true, novusync.ChannelInApp},
		{"email with consent", on, "email", false, true, "email"},
		{"email without consent falls back in-app", on, "email", false, false, novusync.ChannelInApp},
	}
	for _, tc := range cases {
		if got := ChooseChannel(tc.p, "inactivity", tc.preferred, tc.pushOK, tc.emailOK); got != tc.want {
			t.Errorf("%s: got %q want %q", tc.name, got, tc.want)
		}
	}
}

func TestPolicyDefaults(t *testing.T) {
	if CapPerWindow != 2 || CapWindowDays != 7 || MaxUnanswered != 3 {
		t.Fatal("policy constants changed")
	}
	if !strings.HasPrefix(ActorID, "system:") {
		t.Fatalf("actor %q", ActorID)
	}
}
