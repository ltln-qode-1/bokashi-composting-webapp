package recproject

import (
	"strings"
	"testing"
	"time"
)

func TestScanFromBackfillsAttributionWindowOnFirstRun(t *testing.T) {
	now := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
	if got := ScanFrom(now, nil); !got.Equal(now.AddDate(0, 0, -14)) {
		t.Fatalf("first run starts at %v", got)
	}
}

func TestScanFromOverlapsWatermark(t *testing.T) {
	now := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
	through := now.Add(-5 * time.Minute)
	got := ScanFrom(now, &through)
	if !got.Before(through) || through.Sub(got) != scanOverlap {
		t.Fatalf("scan from %v, watermark %v", got, through)
	}
}

func TestHoldCutoffIs24Hours(t *testing.T) {
	now := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
	if got := HoldCutoff(now); now.Sub(got) != 24*time.Hour {
		t.Fatalf("cutoff %v", got)
	}
}

func TestAttributionWindowIs14Days(t *testing.T) {
	if AttributionWindow != 14*24*time.Hour {
		t.Fatalf("window = %v", AttributionWindow)
	}
}

// Every statement must be idempotent and must skip withdrawn users.
func TestStatementsAreIdempotentAndConsentGated(t *testing.T) {
	stmts := map[string]string{
		"impressions": insertImpressions, "clicks": insertClicks,
		"hold": holdClicks, "completions": insertCompletions,
	}
	for name, sql := range stmts {
		if !strings.Contains(sql, "ON CONFLICT") {
			t.Errorf("%s: not idempotent", name)
		}
		if !strings.Contains(sql, "'withdrawn'") {
			t.Errorf("%s: no consent gate", name)
		}
	}
	if !strings.Contains(insertCompletions, "DISTINCT ON (lc.user_id, lc.tutorial_id)") ||
		!strings.Contains(insertCompletions, "ORDER BY lc.user_id, lc.tutorial_id, im.shown_at") {
		t.Error("completion must credit the earliest impression")
	}
	if !strings.Contains(insertClicks, "arm") || !strings.Contains(insertCompletions, "arm") {
		t.Error("outcomes must carry the arm")
	}
}
