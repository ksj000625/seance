package main

import (
	"context"
	"encoding/hex"
	"io"
	"net"
	"net/http"
	"testing"
	"time"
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

// serve must not return while a request is still running: runUI closes the DB right after it.
func TestServe_WaitsForInFlightRequest(t *testing.T) {
	started, release := make(chan struct{}), make(chan struct{})
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(started)
		<-release
		io.WriteString(w, "done")
	})}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	served := make(chan error, 1)
	go func() { served <- serve(ctx, srv, ln) }()
	got := make(chan string, 1)
	go func() {
		resp, err := http.Get("http://" + ln.Addr().String() + "/")
		if err != nil {
			got <- err.Error()
			return
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		got <- string(b)
	}()
	<-started
	cancel()
	select {
	case err := <-served:
		t.Fatalf("serve returned with a request in flight: %v", err)
	case <-time.After(200 * time.Millisecond):
	}
	close(release)
	if err := <-served; err != nil {
		t.Errorf("serve = %v", err)
	}
	if body := <-got; body != "done" {
		t.Errorf("in-flight response = %q", body)
	}
}
