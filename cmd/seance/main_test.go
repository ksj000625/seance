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
