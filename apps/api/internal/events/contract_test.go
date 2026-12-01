package events

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"testing"
)

const repoRoot = "../../../.."

func readRepoFile(t *testing.T, rel string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(repoRoot, rel))
	if err != nil {
		t.Fatalf("read %s: %v", rel, err)
	}
	return string(b)
}

func contractNames(t *testing.T) []string {
	t.Helper()
	var c struct {
		EventTypes []struct {
			Value string `json:"value"`
		} `json:"eventTypes"`
	}
	if err := json.Unmarshal([]byte(readRepoFile(t, "packages/contracts/events.json")), &c); err != nil {
		t.Fatalf("parse events.json: %v", err)
	}
	names := make([]string, 0, len(c.EventTypes))
	for _, e := range c.EventTypes {
		names = append(names, e.Value)
	}
	sort.Strings(names)
	return names
}

var nameToken = regexp.MustCompile(`'([^']+)'|"([^"]+)"|[A-Za-z0-9_]+`)

// nameList splits a comma-separated list of bare, single- or double-quoted names.
func nameList(list string) []string {
	var out []string
	for _, m := range nameToken.FindAllStringSubmatch(list, -1) {
		switch {
		case m[1] != "":
			out = append(out, m[1])
		case m[2] != "":
			out = append(out, m[2])
		default:
			out = append(out, m[0])
		}
	}
	sort.Strings(out)
	return out
}

func assertSameNames(t *testing.T, where string, got, want []string) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%s event names drift from packages/contracts/events.json:\n got  %v\n want %v", where, got, want)
	}
}

func TestGeneratedGoEnumMatchesContract(t *testing.T) {
	got := make([]string, 0, len(EventTypes))
	for _, e := range EventTypes {
		got = append(got, string(e))
	}
	sort.Strings(got)
	assertSameNames(t, "generated Go enum", got, contractNames(t))
}

func TestGeneratedTSEnumMatchesContract(t *testing.T) {
	src := readRepoFile(t, "packages/contracts/ts/events.ts")
	block := regexp.MustCompile(`(?s)export const EventType = \{(.*?)\n\} as const`).FindStringSubmatch(src)
	if block == nil {
		t.Fatal("EventType object not found in packages/contracts/ts/events.ts")
	}
	var got []string
	for _, m := range regexp.MustCompile(`(?m)^\s+\w+:\s*"([^"]+)"`).FindAllStringSubmatch(block[1], -1) {
		got = append(got, m[1])
	}
	sort.Strings(got)
	assertSameNames(t, "generated TS enum", got, contractNames(t))
}

func TestOpenAPIEnumMatchesContract(t *testing.T) {
	src := readRepoFile(t, "packages/contracts/openapi.yaml")
	m := regexp.MustCompile(`(?m)^    EventType:\n\s+type: string\n\s+enum: \[([^\]]*)\]`).FindStringSubmatch(src)
	if m == nil {
		t.Fatal("components.schemas.EventType enum not found in openapi.yaml")
	}
	assertSameNames(t, "openapi.yaml EventType", nameList(m[1]), contractNames(t))
}

// The event_store CHECK is created by migration 0006 and landed migrations are
// never edited, so a later migration may replace the constraint. The last
// definition across the migrations, in order, is the one the database has.
func TestEventStoreCheckMatchesContract(t *testing.T) {
	files, err := filepath.Glob(filepath.Join(repoRoot, "apps/api/db/migrations/*.sql"))
	if err != nil || len(files) == 0 {
		t.Fatalf("no migrations found: %v", err)
	}
	sort.Strings(files)
	re := regexp.MustCompile(`(?is)event_store_event_name_check\s+CHECK\s*\(\s*event_name\s+IN\s*\((.*?)\)\s*\)`)
	var latest, from string
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		up := strings.SplitN(string(b), "-- +goose Down", 2)[0]
		if m := re.FindStringSubmatch(up); m != nil {
			latest, from = m[1], filepath.Base(f)
		}
	}
	if latest == "" {
		t.Fatal("event_store_event_name_check not found in any migration")
	}
	assertSameNames(t, "event_store CHECK ("+from+")", nameList(latest), contractNames(t))
}

func TestPlaceholderEventNameRejected(t *testing.T) {
	for _, name := range []string{"placeholder_event", "test_event", "session_start", ""} {
		if Valid(name, "") {
			t.Errorf("Valid(%q) = true, want false: name is not in events.json", name)
		}
	}
}
