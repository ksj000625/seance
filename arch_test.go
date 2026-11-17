package seance_test

// Enforces the package dependency direction (design doc §6).
// Key rule: backup must not know parse or index — backups must keep running even when the parser breaks.
// When you add an internal package, add it to the allow list here or this test fails.

import (
	"go/build"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const mod = "github.com/ksj000625/seance/internal/"

var allowed = map[string][]string{
	"source":  {},
	"parse":   {},
	"backup":  {"source"},
	"index":   {"source", "parse"},
	"restore": {"source", "index"},
	"web":     {"source", "parse", "index", "restore"},
}

func TestInternalImportDirection(t *testing.T) {
	dirs, err := os.ReadDir("internal")
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range dirs {
		if !d.IsDir() {
			continue
		}
		name := d.Name()
		ok, known := allowed[name]
		if !known {
			t.Errorf("internal/%s: package missing from the arch_test.go allow list", name)
			continue
		}
		pkg, err := build.ImportDir(filepath.Join("internal", name), 0)
		if err != nil {
			t.Fatalf("internal/%s: %v", name, err)
		}
		for _, imp := range pkg.Imports { // test-file imports are excluded (test helpers are free)
			dep, isInternal := strings.CutPrefix(imp, mod)
			if !isInternal {
				continue
			}
			if !contains(ok, dep) {
				t.Errorf("internal/%s → internal/%s is a forbidden dependency", name, dep)
			}
		}
	}
}

func contains(xs []string, x string) bool {
	for _, v := range xs {
		if v == x {
			return true
		}
	}
	return false
}
