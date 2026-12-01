package ruleworker

import (
	"context"
	"encoding/binary"
	"sort"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/gamification"
)

// memSource serves events from memory with the same ordering and cursor
// rule as the SQL source.
type memSource struct {
	events []ReplayEvent
	reads  int
}

func (m *memSource) Page(_ context.Context, from, to time.Time, after Cursor, limit int) ([]ReplayEvent, error) {
	m.reads++
	var out []ReplayEvent
	for _, e := range m.events {
		at := e.Event.OccurredAt
		if at.Before(from) || !at.Before(to) {
			continue
		}
		id := uuid.MustParse(e.Event.EventID)
		if at.Before(after.At) || (at.Equal(after.At) && string(id[:]) <= string(after.EventID[:])) {
			continue
		}
		out = append(out, e)
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i].Event, out[j].Event
		if !a.OccurredAt.Equal(b.OccurredAt) {
			return a.OccurredAt.Before(b.OccurredAt)
		}
		return a.EventID < b.EventID
	})
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

var t0 = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

// makeEvents returns n events, several sharing a timestamp so the event id
// tie-break matters.
func makeEvents(n int) []ReplayEvent {
	out := make([]ReplayEvent, n)
	for i := range out {
		var raw [16]byte
		binary.BigEndian.PutUint64(raw[8:], uint64(i+1))
		out[i] = ReplayEvent{UserID: "u1", Event: gamification.Event{
			EventID:    uuid.UUID(raw).String(),
			Event:      "step_complete",
			OccurredAt: t0.Add(time.Duration(i/3) * time.Second),
		}}
	}
	return out
}

func collect(t *testing.T, src EventSource, after Cursor, stopAfter int) ([]string, []int, Cursor) {
	t.Helper()
	var ids []string
	var sizes []int
	cur := after
	_, err := DrivePages(context.Background(), src, t0, t0.Add(24*time.Hour), after, ReplayPageSize,
		func(page []ReplayEvent, last Cursor) error {
			if stopAfter > 0 && len(sizes) == stopAfter {
				return context.Canceled
			}
			sizes = append(sizes, len(page))
			for _, e := range page {
				ids = append(ids, e.Event.EventID)
			}
			cur = last
			return nil
		})
	if stopAfter == 0 && err != nil {
		t.Fatal(err)
	}
	return ids, sizes, cur
}

func TestDrivePagesPagesOfOneThousand(t *testing.T) {
	src := &memSource{events: makeEvents(2500)}
	ids, sizes, _ := collect(t, src, Cursor{}, 0)
	if len(sizes) != 3 || sizes[0] != 1000 || sizes[1] != 1000 || sizes[2] != 500 {
		t.Fatalf("page sizes = %v, want [1000 1000 500]", sizes)
	}
	if len(ids) != 2500 || !sort.StringsAreSorted(ids) {
		t.Fatalf("read %d events, sorted=%v", len(ids), sort.StringsAreSorted(ids))
	}
}

func TestDrivePagesExactMultipleReadsEmptyTail(t *testing.T) {
	src := &memSource{events: makeEvents(2000)}
	_, sizes, _ := collect(t, src, Cursor{}, 0)
	if len(sizes) != 2 || src.reads != 3 {
		t.Fatalf("sizes = %v, reads = %d, want 2 pages and 3 reads", sizes, src.reads)
	}
}

func TestDrivePagesResumeFromCursor(t *testing.T) {
	events := makeEvents(2500)
	want, _, _ := collect(t, &memSource{events: events}, Cursor{}, 0)

	// The second page fails: the cursor stays at the end of page one.
	first, _, cur := collect(t, &memSource{events: events}, Cursor{}, 1)
	if len(first) != 1000 {
		t.Fatalf("first run applied %d events, want 1000", len(first))
	}
	rest, _, _ := collect(t, &memSource{events: events}, cur, 0)
	got := append(first, rest...)
	if len(got) != len(want) {
		t.Fatalf("resumed total %d, want %d", len(got), len(want))
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("event %d: %s, want %s (gap or repeat on resume)", i, got[i], want[i])
		}
	}
}

func TestApplyPageMatchesStepPerUser(t *testing.T) {
	rule := gamification.Rule{
		ID: "r", Version: 1, DSL: "1", Kind: "badge", Event: "step_complete",
		Condition:     gamification.Condition{Type: "count", Metric: "count", Min: 2},
		Reward:        gamification.Reward{Type: "badge", BadgeID: "b"},
		Repeatability: "once",
	}
	page := makeEvents(4)
	page[1].UserID, page[3].UserID = "u2", "u2"
	states := map[string]gamification.State{}
	got, err := ApplyPage(rule, states, page, func(string) gamification.Options { return gamification.Options{} })
	if err != nil {
		t.Fatal(err)
	}
	// Each user has two events, so each earns the badge once, on its second.
	if len(got) != 2 || got[0].UserID != "u1" || got[1].UserID != "u2" {
		t.Fatalf("awards = %+v", got)
	}
	if states["u1"].N != 2 || states["u2"].N != 2 {
		t.Fatalf("states = %+v", states)
	}
}
