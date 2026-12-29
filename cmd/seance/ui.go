package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"syscall"
	"time"

	"github.com/ksj000625/seance/internal/web"
)

// newToken returns 16 random bytes as 32 hex characters.
func newToken() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

func runUI(args []string) int {
	if len(args) != 0 {
		fmt.Fprintln(os.Stderr, "usage: seance ui")
		return 2
	}
	c, db, ok := openIndex("ui")
	if !ok {
		return 1
	}
	defer db.Close()
	token, err := newToken()
	if err != nil {
		fmt.Fprintln(os.Stderr, "ui:", err)
		return 1
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		fmt.Fprintln(os.Stderr, "ui:", err)
		return 1
	}
	host := ln.Addr().String()
	url := "http://" + host + "/?t=" + token
	fmt.Println("seance ui:", url)
	fmt.Println("press Ctrl-C to stop")
	if err := exec.Command("open", url).Run(); err != nil {
		fmt.Fprintln(os.Stderr, "ui: could not open a browser, open the URL above:", err)
	}

	srv := &http.Server{Handler: web.Handler(db, c, token, host), ReadHeaderTimeout: 10 * time.Second}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := serve(ctx, srv, ln); err != nil {
		fmt.Fprintln(os.Stderr, "ui:", err)
		return 1
	}
	return 0
}

// serve runs srv on ln until ctx is done, then returns once in-flight requests finish (or after 5s),
// so the caller can close the DB behind them.
func serve(ctx context.Context, srv *http.Server, ln net.Listener) error {
	// Serve blocks, so the signal wait needs its own goroutine to call Shutdown.
	done := make(chan struct{})
	go func() {
		defer close(done)
		<-ctx.Done()
		sctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		// Shutdown waits for in-flight requests (a restore cleans up its temp file); after the
		// timeout the remaining ones are dropped when the process exits.
		srv.Shutdown(sctx)
	}()
	if err := srv.Serve(ln); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	<-done // Serve returns as soon as Shutdown starts; keep the DB open until handlers finish
	return nil
}
