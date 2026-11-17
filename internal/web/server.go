// Package web is the local web UI for `seance ui`. Bound to 127.0.0.1 only; a random token is required.
package web

import (
	"net/http"

	"github.com/ksj000625/seance/internal/index"
	"github.com/ksj000625/seance/internal/source"
)

func Handler(db *index.DB, c source.Config, token, host string) http.Handler {
	panic("not implemented (Task 11)")
}
