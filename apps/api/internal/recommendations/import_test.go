package recommendations

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Content delivery and progress routes must never reach the recommendation
// package; only the router wires it in.
func TestNotImportedByContentOrProgress(t *testing.T) {
	const needle = "internal/recommendations"
	for _, dir := range []string{"bundle", "progress", "learner", "completions", "configver"} {
		files, _ := filepath.Glob(filepath.Join("..", dir, "*.go"))
		for _, f := range files {
			src, err := os.ReadFile(f)
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(string(src), needle) {
				t.Errorf("%s imports the recommendations package", f)
			}
		}
	}
}
