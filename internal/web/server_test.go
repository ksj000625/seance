package web

import (
	"bytes"
	"compress/gzip"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ksj000625/seance/internal/index"
	"github.com/ksj000625/seance/internal/source"
)

const (
	tok     = "0123456789abcdef0123456789abcdef"
	host    = "127.0.0.1:53211"
	uuid1   = "11111111-1111-4111-8111-111111111111"
	key1    = "claude:" + uuid1
	proj    = "-Users-me-app"
	mainRel = proj + "/" + uuid1 + ".jsonl"
)

type fixture struct {
	c  source.Config
	db *index.DB
	h  http.Handler
}

func setup(t *testing.T) *fixture {
	t.Helper()
	base := t.TempDir()
	c := source.Config{
		ClaudeRoot: filepath.Join(base, "claude", "projects"),
		CodexRoot:  filepath.Join(base, "codex"),
		DataDir:    filepath.Join(base, "data dir"),
	}
	if err := os.MkdirAll(c.DataDir, 0o755); err != nil {
		t.Fatal(err)
	}
	db, err := index.Open(filepath.Join(c.DataDir, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return &fixture{c, db, Handler(db, c, tok, host)}
}

func jsonl(cwd, text string) string { return jsonlID(uuid1, cwd, text) }

func jsonlID(id, cwd, text string) string {
	return `{"type":"user","sessionId":"` + id + `","cwd":"` + cwd + `","timestamp":"2026-01-02T01:00:00Z","message":{"role":"user","content":"` + text + `"}}` + "\n"
}

func gz(s string) string {
	var b bytes.Buffer
	w := gzip.NewWriter(&b)
	io.WriteString(w, s)
	w.Close()
	return b.String()
}

func write(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func (f *fixture) src() string { return filepath.Join(f.c.ClaudeRoot, filepath.FromSlash(mainRel)) }

// session backs up uuid1 under backupRel; the source file exists only when present is set.
func (f *fixture) session(t *testing.T, backupRel, content string, present bool) {
	t.Helper()
	write(t, f.c.BackupPath(source.Claude, backupRel), content)
	if present {
		write(t, f.src(), "source\n")
	}
	if _, err := f.db.Update(f.c, io.Discard); err != nil {
		t.Fatal(err)
	}
}

func (f *fixture) do(t *testing.T, method, target string, cookie bool, body url.Values) *httptest.ResponseRecorder {
	t.Helper()
	var r io.Reader
	if body != nil {
		r = strings.NewReader(body.Encode())
	}
	req := httptest.NewRequest(method, target, r)
	req.Host = host
	if body != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	if cookie {
		req.AddCookie(&http.Cookie{Name: cookieName, Value: tok})
	}
	w := httptest.NewRecorder()
	f.h.ServeHTTP(w, req)
	return w
}

func (f *fixture) get(t *testing.T, target string) *httptest.ResponseRecorder {
	t.Helper()
	return f.do(t, "GET", target, true, nil)
}

func detail(key string) string { return "/s/" + url.PathEscape(key) }

func wantCode(t *testing.T, w *httptest.ResponseRecorder, code int) {
	t.Helper()
	if w.Code != code {
		t.Fatalf("status = %d, want %d; body: %s", w.Code, code, w.Body.String())
	}
}

func TestUI_NoTokenForbidden(t *testing.T) {
	f := setup(t)
	wantCode(t, f.do(t, "GET", "/", false, nil), 403)
}

func TestUI_WrongTokenForbidden(t *testing.T) {
	f := setup(t)
	wantCode(t, f.do(t, "GET", "/?t=wrong", false, nil), 403)
	req := httptest.NewRequest("GET", "/", nil)
	req.Host = host
	req.AddCookie(&http.Cookie{Name: cookieName, Value: "wrong"})
	w := httptest.NewRecorder()
	f.h.ServeHTTP(w, req)
	wantCode(t, w, 403)
}

func TestUI_TokenSetsCookie(t *testing.T) {
	f := setup(t)
	f.session(t, mainRel, jsonl("/Users/me/app", "backup engine offsets"), true)
	w := f.do(t, "GET", "/search?q=engine&t="+tok, false, nil)
	wantCode(t, w, http.StatusFound)
	if loc := w.Header().Get("Location"); loc != "/search?q=engine" {
		t.Errorf("Location = %q", loc)
	}
	sc := w.Header().Get("Set-Cookie")
	for _, want := range []string{cookieName + "=" + tok, "HttpOnly", "SameSite=Strict", "Path=/"} {
		if !strings.Contains(sc, want) {
			t.Errorf("Set-Cookie %q lacks %q", sc, want)
		}
	}
	w = f.get(t, "/")
	wantCode(t, w, 200)
	if !strings.Contains(w.Body.String(), "backup engine offsets") {
		t.Errorf("list lacks session title: %s", w.Body.String())
	}
}

func TestUI_WrongHostForbidden(t *testing.T) {
	f := setup(t)
	req := httptest.NewRequest("GET", "/", nil)
	req.Host = "evil.com"
	req.AddCookie(&http.Cookie{Name: cookieName, Value: tok})
	w := httptest.NewRecorder()
	f.h.ServeHTTP(w, req)
	wantCode(t, w, 403)
}

func TestUI_WrongHostWithTokenForbidden(t *testing.T) {
	f := setup(t)
	req := httptest.NewRequest("GET", "/?t="+tok, nil)
	req.Host = "evil.com"
	w := httptest.NewRecorder()
	f.h.ServeHTTP(w, req)
	wantCode(t, w, 403)
	if sc := w.Header().Get("Set-Cookie"); sc != "" {
		t.Errorf("Set-Cookie on wrong host: %q", sc)
	}
}

func TestUI_TokenRedirectStaysLocal(t *testing.T) {
	f := setup(t)
	req := httptest.NewRequest("GET", "/?t="+tok, nil)
	req.Host = host
	req.URL.Path = "//evil.com"
	w := httptest.NewRecorder()
	f.h.ServeHTTP(w, req)
	wantCode(t, w, http.StatusFound)
	if loc := w.Header().Get("Location"); !strings.HasPrefix(loc, "/") || strings.HasPrefix(loc, "//") {
		t.Errorf("Location = %q", loc)
	}
}

func TestUI_SecurityHeaders(t *testing.T) {
	f := setup(t)
	for _, w := range []*httptest.ResponseRecorder{f.do(t, "GET", "/", false, nil), f.get(t, "/")} {
		if got := w.Header().Get("Content-Security-Policy"); got != "default-src 'self'; frame-ancestors 'none'" {
			t.Errorf("CSP = %q", got)
		}
		if w.Header().Get("X-Content-Type-Options") != "nosniff" || w.Header().Get("Referrer-Policy") != "no-referrer" {
			t.Errorf("headers = %v", w.Header())
		}
	}
}

func TestUI_RestoreNeedsFormToken(t *testing.T) {
	f := setup(t)
	content := jsonl("/Users/me/app", "deleted one")
	f.session(t, mainRel, content, false)
	target := detail(key1) + "/restore"
	wantCode(t, f.do(t, "POST", target, true, url.Values{}), 403)
	wantCode(t, f.do(t, "POST", target, true, url.Values{"token": {"wrong"}}), 403)
	wantCode(t, f.do(t, "POST", target, false, url.Values{"token": {tok}}), 403)
	if _, err := os.Lstat(f.src()); err == nil {
		t.Fatal("restored without form token")
	}
	w := f.do(t, "POST", target, true, url.Values{"token": {tok}})
	wantCode(t, w, http.StatusSeeOther)
	if loc := w.Header().Get("Location"); loc != detail(key1) {
		t.Errorf("Location = %q", loc)
	}
	if b, err := os.ReadFile(f.src()); err != nil || string(b) != content {
		t.Errorf("restored = %q, %v", b, err)
	}
}

func TestUI_GetNeverRestores(t *testing.T) {
	f := setup(t)
	f.session(t, mainRel, jsonl("/Users/me/app", "deleted one"), false)
	for _, target := range []string{detail(key1) + "/restore", detail(key1) + "/restore?token=" + tok, detail(key1)} {
		if w := f.get(t, target); w.Code == http.StatusSeeOther {
			t.Errorf("GET %s = 303", target)
		}
	}
	if _, err := os.Lstat(f.src()); err == nil {
		t.Fatal("GET restored the session")
	}
}

func TestUI_RestoreNeverOverwrites(t *testing.T) {
	f := setup(t)
	f.session(t, mainRel, jsonl("/Users/me/app", "deleted one"), false)
	write(t, f.src(), "newer bytes") // appears after indexing: the index still says deleted
	w := f.do(t, "POST", detail(key1)+"/restore", true, url.Values{"token": {tok}})
	wantCode(t, w, http.StatusConflict)
	if b, _ := os.ReadFile(f.src()); string(b) != "newer bytes" {
		t.Errorf("source = %q", b)
	}
}

// #42: after a partial failure the main file is back and the page drops its Restore button,
// so the message points at the CLI rerun.
func TestUI_RestorePartialFailurePointsAtCLI(t *testing.T) {
	f := setup(t)
	sub := f.c.BackupPath(source.Claude, proj+"/"+uuid1+"/subagents/agent-a.jsonl")
	write(t, sub, jsonl("/Users/me/app", "sub task"))
	f.session(t, mainRel, jsonl("/Users/me/app", "deleted one"), false)
	if err := os.Remove(sub); err != nil {
		t.Fatal(err)
	}
	w := f.do(t, "POST", detail(key1)+"/restore", true, url.Values{"token": {tok}})
	wantCode(t, w, http.StatusInternalServerError)
	if body := w.Body.String(); !strings.Contains(body, "run `seance restore "+uuid1+"`") {
		t.Errorf("body = %q", body)
	}
	if _, err := os.Lstat(f.src()); err != nil {
		t.Errorf("main file not restored: %v", err)
	}
}

func TestUI_EscapesTranscript(t *testing.T) {
	f := setup(t)
	f.session(t, mainRel, jsonl("/Users/me/<script>cwd</script>", "<script>alert(1)</script>"), true)
	for _, target := range []string{"/", "/?project=" + url.QueryEscape("/Users/me/<script>cwd</script>"), "/search?q=alert", detail(key1)} {
		w := f.get(t, target)
		wantCode(t, w, 200)
		body := w.Body.String()
		if strings.Contains(body, "<script>") {
			t.Errorf("%s: unescaped <script>: %s", target, body)
		}
		if !strings.Contains(body, "&lt;script&gt;") {
			t.Errorf("%s: no escaped script: %s", target, body)
		}
	}
}

func TestUI_GzTranscriptAndPrevLink(t *testing.T) {
	f := setup(t)
	f.session(t, mainRel+".gz", gz(jsonl("/Users/me/app", "current generation")), true)
	write(t, f.c.BackupPath(source.Claude, mainRel+".gz.prev-20260101T000000-1"), gz("<!DOCTYPE html><script>alert(1)</script>\n"))
	w := f.get(t, detail(key1))
	wantCode(t, w, 200)
	body := w.Body.String()
	if !strings.Contains(body, "current generation") {
		t.Errorf("no transcript: %s", body)
	}
	link := detail(key1) + "/raw?g=1"
	if !strings.Contains(body, `href="`+link+`"`) {
		t.Fatalf("no prev link %s: %s", link, body)
	}
	w = f.get(t, link)
	wantCode(t, w, 200)
	if w.Body.String() != "<!DOCTYPE html><script>alert(1)</script>\n" {
		t.Errorf("raw = %q", w.Body.String())
	}
	// HTML-looking bytes: without an explicit type, Go would sniff text/html.
	if ct := w.Header().Get("Content-Type"); ct != "text/plain; charset=utf-8" {
		t.Errorf("Content-Type = %q", ct)
	}
	if w.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Error("raw lacks nosniff")
	}
	w = f.get(t, detail(key1)+"/raw?g=0")
	wantCode(t, w, 200)
	if !strings.Contains(w.Body.String(), "current generation") {
		t.Errorf("raw g=0 = %q", w.Body.String())
	}
}

func TestUI_NoPrevNoRawLinks(t *testing.T) {
	f := setup(t)
	f.session(t, mainRel, jsonl("/Users/me/app", "only one"), true)
	if body := f.get(t, detail(key1)).Body.String(); strings.Contains(body, "/raw?") {
		t.Errorf("raw link without previous generations: %s", body)
	}
}

func TestUI_RawBadGeneration(t *testing.T) {
	f := setup(t)
	f.session(t, mainRel, jsonl("/Users/me/app", "only one"), true)
	for g, code := range map[string]int{"": 400, "x": 400, "../..": 400, "%2F..%2Fstate.db": 400, "-1": 404, "1": 404, "99": 404} {
		if w := f.get(t, detail(key1)+"/raw?g="+g); w.Code != code {
			t.Errorf("g=%q: status %d, want %d", g, w.Code, code)
		}
	}
	wantCode(t, f.get(t, detail("claude:nope")+"/raw?g=0"), 404)
}

func TestUI_RestoreButtonOnlyWhenDeleted(t *testing.T) {
	f := setup(t)
	f.session(t, mainRel, jsonl("/Users/me/app", "still here"), true)
	if body := f.get(t, detail(key1)).Body.String(); strings.Contains(body, "Restore") {
		t.Errorf("Restore shown for present session: %s", body)
	}
	if err := os.Remove(f.src()); err != nil {
		t.Fatal(err)
	}
	if _, err := f.db.Update(f.c, io.Discard); err != nil {
		t.Fatal(err)
	}
	body := f.get(t, detail(key1)).Body.String()
	if !strings.Contains(body, "Restore") || !strings.Contains(body, "source deleted") {
		t.Errorf("no Restore for deleted session: %s", body)
	}
}

func TestUI_SubagentLinkAndDeletedFilter(t *testing.T) {
	f := setup(t)
	write(t, f.c.BackupPath(source.Claude, proj+"/"+uuid1+"/subagents/agent-a.jsonl"), jsonl("/Users/me/app", "sub task"))
	f.session(t, mainRel, jsonl("/Users/me/app", "parent task"), true)
	body := f.get(t, detail(key1)).Body.String()
	sub := "claude-sub:" + proj + "/" + uuid1 + "/subagents/agent-a.jsonl"
	if !strings.Contains(body, `href="`+detail(sub)+`"`) {
		t.Fatalf("no subagent link: %s", body)
	}
	wantCode(t, f.get(t, detail(sub)), 200)
	if body := f.get(t, "/?deleted=1").Body.String(); strings.Contains(body, "parent task") {
		t.Errorf("deleted filter shows present session: %s", body)
	}
}

func TestUI_StaticServed(t *testing.T) {
	f := setup(t)
	w := f.get(t, "/static/app.js")
	wantCode(t, w, 200)
	if !strings.Contains(w.Body.String(), "clipboard") {
		t.Errorf("app.js = %q", w.Body.String())
	}
}

func TestUI_NoCWDFilter(t *testing.T) {
	f := setup(t)
	const uuid2 = "22222222-2222-4222-8222-222222222222"
	write(t, f.c.BackupPath(source.Claude, proj+"/"+uuid2+".jsonl"),
		`{"type":"user","sessionId":"`+uuid2+`","timestamp":"2026-01-03T01:00:00Z","message":{"role":"user","content":"cwdless task"}}`+"\n")
	f.session(t, mainRel, jsonl("/Users/me/app", "app task"), true)
	body := f.get(t, "/?project=").Body.String()
	if !strings.Contains(body, "cwdless task") || strings.Contains(body, "app task</a>") {
		t.Errorf("?project= should list only sessions without cwd: %s", body)
	}
	if body := f.get(t, "/").Body.String(); !strings.Contains(body, "app task</a>") || !strings.Contains(body, "cwdless task</a>") {
		t.Errorf("unfiltered list incomplete: %s", body)
	}
}

func TestUI_MissingBackupDirStillRenders(t *testing.T) {
	f := setup(t)
	f.session(t, mainRel, jsonl("/Users/me/app", "vanished backup"), true)
	if err := os.RemoveAll(filepath.Dir(f.c.BackupPath(source.Claude, mainRel))); err != nil {
		t.Fatal(err)
	}
	w := f.get(t, detail(key1))
	wantCode(t, w, 200)
	if !strings.Contains(w.Body.String(), "could not read transcript") {
		t.Errorf("body: %s", w.Body.String())
	}
	wantCode(t, f.get(t, detail(key1)+"/raw?g=0"), 404)
}

// tree indexes one session per cwd; uuids are derived from the position.
func (f *fixture) tree(t *testing.T, cwds ...string) {
	t.Helper()
	for i, cwd := range cwds {
		id := strings.Repeat(string(rune('a'+i)), 8) + "-0000-4000-8000-000000000000"
		write(t, f.c.BackupPath(source.Claude, proj+"/"+id+".jsonl"), jsonlID(id, cwd, "task "+cwd))
	}
	if _, err := f.db.Update(f.c, io.Discard); err != nil {
		t.Fatal(err)
	}
}

func TestUI_TreeOpensSelectedPath(t *testing.T) {
	f := setup(t)
	f.tree(t, "/Users/me/app", "/Users/me/infra/a", "/Users/me/infra/b", "/srv/one", "/srv/two")
	body := f.get(t, "/?project="+url.QueryEscape("/Users/me/infra/a")).Body.String()
	if n := strings.Count(body, "<details open>"); n != 2 {
		t.Errorf("open details = %d, want 2: %s", n, body)
	}
	if n := strings.Count(body, "<details>"); n != 1 {
		t.Errorf("closed details = %d, want 1 (/srv): %s", n, body)
	}
	if !strings.Contains(body, `href="/?project=%2fUsers%2fme%2finfra%2fa"`) {
		t.Errorf("no cwd link: %s", body)
	}
	if body := f.get(t, "/").Body.String(); strings.Contains(body, "<details open>") {
		t.Errorf("open without selection: %s", body)
	}
}

func TestUI_TreeEscapesLabels(t *testing.T) {
	f := setup(t)
	f.tree(t, "/Users/me/<script>x", "/Users/me/app")
	body := f.get(t, "/").Body.String()
	if strings.Contains(body, "<script>") || !strings.Contains(body, "&lt;script&gt;x") {
		t.Errorf("label not escaped: %s", body)
	}
}

// A subagent page resumes and restores through its parent session (#56).
func TestUI_SubagentPageUsesParent(t *testing.T) {
	f := setup(t)
	write(t, f.c.BackupPath(source.Claude, proj+"/"+uuid1+"/subagents/agent-a.jsonl"), jsonl("/Users/me/app", "sub task"))
	f.session(t, mainRel, jsonl("/Users/me/app", "parent task"), false)
	sub := "claude-sub:" + proj + "/" + uuid1 + "/subagents/agent-a.jsonl"
	body := f.get(t, detail(sub)).Body.String()
	if !strings.Contains(body, "claude --resume "+uuid1) || strings.Contains(body, "--resume agent-a") ||
		!strings.Contains(body, `href="`+detail(key1)+`"`) || !strings.Contains(body, "Restore") {
		t.Errorf("subagent page: %s", body)
	}
	w := f.do(t, "POST", detail(sub)+"/restore", true, url.Values{"token": {tok}})
	wantCode(t, w, http.StatusSeeOther)
	if loc := w.Header().Get("Location"); loc != detail(key1) {
		t.Errorf("redirect to %q, want the parent", loc)
	}
	if _, err := os.Lstat(f.src()); err != nil {
		t.Errorf("parent main file not restored: %v", err)
	}
}

// Parent present, subagent deleted: only the subagent page offers Restore, so it must show and work.
func TestUI_SubagentPageRestoresMissingSubagent(t *testing.T) {
	f := setup(t)
	rel := proj + "/" + uuid1 + "/subagents/agent-a.jsonl"
	write(t, f.c.BackupPath(source.Claude, rel), jsonl("/Users/me/app", "sub task"))
	f.session(t, mainRel, jsonl("/Users/me/app", "parent task"), true)
	sub := "claude-sub:" + rel
	if body := f.get(t, detail(sub)).Body.String(); !strings.Contains(body, "/restore") {
		t.Errorf("no Restore on a deleted subagent with a present parent: %s", body)
	}
	wantCode(t, f.do(t, "POST", detail(sub)+"/restore", true, url.Values{"token": {tok}}), http.StatusSeeOther)
	if _, err := os.Lstat(filepath.Join(f.c.ClaudeRoot, filepath.FromSlash(rel))); err != nil {
		t.Errorf("subagent file not restored: %v", err)
	}
}

func TestUI_OrphanSubagent(t *testing.T) {
	f := setup(t)
	write(t, f.c.BackupPath(source.Claude, proj+"/"+uuid1+"/subagents/agent-a.jsonl"), jsonl("/Users/me/app", "sub task"))
	if _, err := f.db.Update(f.c, io.Discard); err != nil {
		t.Fatal(err)
	}
	sub := "claude-sub:" + proj + "/" + uuid1 + "/subagents/agent-a.jsonl"
	w := f.get(t, detail(sub))
	wantCode(t, w, 200)
	if body := w.Body.String(); strings.Contains(body, "--resume") || strings.Contains(body, "/restore") || !strings.Contains(body, "not indexed") {
		t.Errorf("orphan subagent page: %s", body)
	}
	wantCode(t, f.do(t, "POST", detail(sub)+"/restore", true, url.Values{"token": {tok}}), http.StatusConflict)
}
