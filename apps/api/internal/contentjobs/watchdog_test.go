package contentjobs

import "testing"

func TestWatchdogAlertsOncePerKey(t *testing.T) {
	w := &Watchdog{}
	if !w.first("overdue:tutorial:tut_1:2") {
		t.Fatal("first sighting should alert")
	}
	if w.first("overdue:tutorial:tut_1:2") {
		t.Fatal("second sighting should not alert")
	}
	if !w.first("overdue:tutorial:tut_1:3") {
		t.Fatal("another version should alert")
	}
}
