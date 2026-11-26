package main

import (
	"strings"
	"testing"
)

func TestPlist(t *testing.T) {
	p := plist("/usr/local/bin/seance", "/Users/me/Library/Application Support/seance")
	for _, want := range []string{
		"<string>local.seance.sync</string>",
		"<string>/usr/local/bin/seance</string>",
		"<string>sync</string>",
		"<key>StartInterval</key>\n\t<integer>300</integer>",
		"<key>RunAtLoad</key>\n\t<true/>",
		"<key>StandardOutPath</key>\n\t<string>/Users/me/Library/Application Support/seance/logs/sync.log</string>",
		"<key>StandardErrorPath</key>\n\t<string>/Users/me/Library/Application Support/seance/logs/sync.log</string>",
	} {
		if !strings.Contains(p, want) {
			t.Errorf("plist missing %q\n%s", want, p)
		}
	}
}

func TestPlistEscapesXML(t *testing.T) {
	p := plist("/a&b/seance", "/d<e>")
	if !strings.Contains(p, "<string>/a&amp;b/seance</string>") {
		t.Errorf("exe not escaped:\n%s", p)
	}
	if !strings.Contains(p, "/d&lt;e&gt;/logs/sync.log") {
		t.Errorf("dataDir not escaped:\n%s", p)
	}
}
