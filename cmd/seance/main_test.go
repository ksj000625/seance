package main

import (
	"errors"
	"os"
	"testing"
)

// TestMain keeps every test away from the real claude and codex CLIs; tests that need them install their own stubs.
func TestMain(m *testing.M) {
	lookPath = func(string) (string, error) { return "", errors.New("not found") }
	runCLI = func(string, ...string) (string, error) { return "", errors.New("real CLIs are disabled in tests") }
	os.Exit(m.Run())
}

func TestAppVersion(t *testing.T) {
	if got := appVersion(); got != "dev" {
		t.Errorf("unstamped test binary: appVersion() = %q, want dev", got)
	}
	old := version
	t.Cleanup(func() { version = old })
	version = "v1.2.3"
	if got := appVersion(); got != "v1.2.3" {
		t.Errorf("stamped: appVersion() = %q, want v1.2.3", got)
	}
}
