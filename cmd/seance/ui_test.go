package main

import (
	"encoding/hex"
	"testing"
)

func TestNewToken_Hex32(t *testing.T) {
	a, err := newToken()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := hex.DecodeString(a); err != nil || len(a) != 32 {
		t.Errorf("token %q: %v", a, err)
	}
	if b, _ := newToken(); a == b {
		t.Error("two tokens are equal")
	}
}
