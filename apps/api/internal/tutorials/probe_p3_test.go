package tutorials

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// Probe P3 (BCW-150): pins what the committed schema and the step hook say
// about the steps table, row ids across a reorder, and stepId uniqueness.
// The research assumed Payload (tutorials_steps, per-row ids); the repo has
// none. See docs/probes/p3-payload-array-step-ids/README.md.

func migrationsText(t *testing.T) map[string]string {
	t.Helper()
	files, err := filepath.Glob("../../db/migrations/*.sql")
	if err != nil || len(files) == 0 {
		t.Fatalf("no migrations found: %v", err)
	}
	out := make(map[string]string, len(files))
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		out[filepath.Base(f)] = string(b)
	}
	return out
}

func TestP3StepsAreAJSONBColumnNotATable(t *testing.T) {
	ms := migrationsText(t)
	stepsTable := regexp.MustCompile(`(?i)CREATE TABLE\s+tutorials?_steps\b`)
	for name, sql := range ms {
		if stepsTable.MatchString(sql) {
			t.Fatalf("%s creates a steps table; the probe note must be updated", name)
		}
	}
	sql := ms["0021_tutorials.sql"]
	if !regexp.MustCompile(`steps\s+JSONB\s+NOT NULL DEFAULT '\[\]'`).MatchString(sql) {
		t.Fatal("tutorial_versions.steps is no longer a JSONB array column")
	}
	if !strings.Contains(sql, "CREATE TABLE tutorial_versions") {
		t.Fatal("tutorial_versions table missing")
	}
}

func TestP3NoDatabaseConstraintOnStepID(t *testing.T) {
	sql := migrationsText(t)["0021_tutorials.sql"]
	if regexp.MustCompile(`(?i)step_?id`).MatchString(sql) {
		t.Fatal("0021 now mentions a step id constraint; uniqueness is no longer app-only")
	}
}

func TestP3ReorderKeepsRowIDs(t *testing.T) {
	prev := []Step{{StepID: "stp_aaaaaaaa", Body: "a"}, {StepID: "stp_bbbbbbbb", Body: "b"}, {StepID: "stp_cccccccc", Body: "c"}}
	got, err := PrepareSteps(prev, []Step{prev[2], prev[0], prev[1]})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"stp_cccccccc", "stp_aaaaaaaa", "stp_bbbbbbbb"}
	for i, id := range want {
		if got[i].StepID != id {
			t.Fatalf("position %d: got %q want %q", i, got[i].StepID, id)
		}
	}
}

func TestP3StepIDUniqueOnlyWithinOneVersion(t *testing.T) {
	step := Step{StepID: "shared", Body: "x"}
	if _, err := Normalize(Content{Title: "one", Steps: []Step{step, step}}); err == nil {
		t.Fatal("duplicate stepId inside one version was accepted")
	}
	for _, title := range []string{"one", "two"} {
		if _, err := Normalize(Content{Title: title, Steps: []Step{step}}); err != nil {
			t.Fatalf("same stepId in another tutorial rejected: %v", err)
		}
	}
}
