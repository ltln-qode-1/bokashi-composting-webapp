package reminders

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
)

type fakeExec struct {
	sql  string
	args []any
	n    int64
	err  error
}

func (f *fakeExec) Exec(_ context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	f.sql, f.args = sql, args
	return pgconn.NewCommandTag("UPDATE " + string(rune('0'+f.n))), f.err
}

func TestApplyCancelStep(t *testing.T) {
	f := &fakeExec{n: 2}
	n, err := ApplyCancelStep(context.Background(), f, Completion{UserID: "u1", TutorialID: "t1", StepID: "s1"})
	if err != nil || n != 2 {
		t.Fatalf("n=%d err=%v", n, err)
	}
	if f.args[0] != "u1" || f.args[1] != "s1" || f.args[2] != "t1" || f.args[3] != "step_completed" {
		t.Fatalf("args = %v", f.args)
	}
}

func TestApplyCancelTutorial(t *testing.T) {
	f := &fakeExec{n: 1}
	n, err := ApplyCancelTutorial(context.Background(), f, Completion{UserID: "u1", TutorialID: "t1"})
	if err != nil || n != 1 {
		t.Fatalf("n=%d err=%v", n, err)
	}
	if f.args[2] != "tutorial_completed" {
		t.Fatalf("args = %v", f.args)
	}
}

// REM-33-04: every statement is scoped to the completing user.
func TestApplyCancelScopedToUser(t *testing.T) {
	for _, q := range []string{cancelStepSQL, cancelTutorialSQL} {
		if !strings.Contains(q, "user_id = $1") {
			t.Fatalf("statement not scoped to user: %s", q)
		}
	}
}

// REM-33-03 (known limitation): a row already in sending is not cancelled, so
// a completion racing the dispatcher still gets that one reminder. The
// statements must therefore only select pending and deferred rows.
func TestApplyCancelLeavesSendingRows(t *testing.T) {
	for _, q := range []string{cancelStepSQL, cancelTutorialSQL} {
		if !strings.Contains(q, "status IN ('pending','deferred')") || strings.Contains(q, "sending") {
			t.Fatalf("statement must only target pending and deferred: %s", q)
		}
	}
}

func TestApplyCancelValidationAndErrors(t *testing.T) {
	ctx := context.Background()
	if _, err := ApplyCancelStep(ctx, &fakeExec{}, Completion{UserID: "u"}); err == nil {
		t.Fatal("step without step id accepted")
	}
	if _, err := ApplyCancelTutorial(ctx, &fakeExec{}, Completion{StepID: "s"}); err == nil {
		t.Fatal("tutorial without ids accepted")
	}
	boom := errors.New("boom")
	if _, err := ApplyCancelStep(ctx, &fakeExec{err: boom}, Completion{UserID: "u", StepID: "s"}); !errors.Is(err, boom) {
		t.Fatalf("err = %v", err)
	}
}
