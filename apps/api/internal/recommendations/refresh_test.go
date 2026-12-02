package recommendations

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

func TestHoldoutBucketStableAndBounded(t *testing.T) {
	for _, u := range []string{"u1", "u2", "learner-xyz"} {
		b := HoldoutBucket(u, "salt")
		if b < 0 || b > 99 {
			t.Fatalf("bucket %d out of range", b)
		}
		if b != HoldoutBucket(u, "salt") {
			t.Fatalf("bucket not stable for %s", u)
		}
		want := ArmTreatment
		if b < HoldoutPercent {
			want = ArmHoldout
		}
		if got := AssignArm(u, "salt"); got != want {
			t.Fatalf("arm %s, want %s", got, want)
		}
	}
}

func TestHoldoutShareNearTenPercent(t *testing.T) {
	n, hold := 5000, 0
	for i := 0; i < n; i++ {
		if AssignArm("user-"+string(rune('a'+i%26))+itoa(i), "s") == ArmHoldout {
			hold++
		}
	}
	if hold < n*7/100 || hold > n*13/100 {
		t.Fatalf("holdout share %d/%d outside 7-13%%", hold, n)
	}
}

func itoa(i int) string {
	if i == 0 {
		return "0"
	}
	s := ""
	for ; i > 0; i /= 10 {
		s = string(rune('0'+i%10)) + s
	}
	return s
}

func TestBackoffDoubles(t *testing.T) {
	if Backoff(1) != 3*time.Second || Backoff(2) != 6*time.Second {
		t.Fatalf("backoff %v %v", Backoff(1), Backoff(2))
	}
}

func TestNextRunIsUTCNightly(t *testing.T) {
	j := &RefreshJob{Hour: 4, Minute: 0}
	loc := time.FixedZone("x", 7*3600)
	got := j.NextRun(time.Date(2026, 1, 1, 12, 0, 0, 0, loc)) // 05:00 UTC
	if want := time.Date(2026, 1, 2, 4, 0, 0, 0, time.UTC); !got.Equal(want) {
		t.Fatalf("got %v want %v", got, want)
	}
}

type failPool struct{ begins int }

func (p *failPool) Begin(context.Context) (pgx.Tx, error) {
	p.begins++
	return nil, errors.New("down")
}

func TestRunOnceFailsFastWithoutSalt(t *testing.T) {
	p := &failPool{}
	j := &RefreshJob{Pool: p, Catalog: fakeCatalog{}}
	if _, err := j.RunWithRetry(context.Background()); !errors.Is(err, ErrNoHoldoutSalt) {
		t.Fatalf("err = %v", err)
	}
	if p.begins != 0 {
		t.Fatal("job touched the database without a salt")
	}
}

func TestRetryThreeAttemptsWithBackoff(t *testing.T) {
	p := &failPool{}
	var waits []time.Duration
	j := &RefreshJob{
		Pool: p, Catalog: fakeCatalog{}, HoldoutSalt: "s",
		Sleep: func(_ context.Context, d time.Duration) error { waits = append(waits, d); return nil },
	}
	if _, err := j.RunWithRetry(context.Background()); err == nil {
		t.Fatal("want error")
	}
	if p.begins != MaxAttempts {
		t.Fatalf("attempts = %d", p.begins)
	}
	if len(waits) != 2 || waits[0] != 3*time.Second || waits[1] != 6*time.Second {
		t.Fatalf("waits = %v", waits)
	}
}
