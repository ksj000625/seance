package main

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"

	"github.com/ksj000625/seance/internal/source"
)

const launchdLabel = "local.seance.sync"

func xmlEsc(s string) string {
	var b bytes.Buffer
	_ = xml.EscapeText(&b, []byte(s)) // bytes.Buffer never fails
	return b.String()
}

func plist(exe, dataDir string) string {
	log := xmlEsc(filepath.Join(dataDir, "logs", "sync.log"))
	return `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>Label</key>
	<string>` + launchdLabel + `</string>
	<key>ProgramArguments</key>
	<array>
		<string>` + xmlEsc(exe) + `</string>
		<string>sync</string>
	</array>
	<key>StartInterval</key>
	<integer>300</integer>
	<key>RunAtLoad</key>
	<true/>
	<key>StandardOutPath</key>
	<string>` + log + `</string>
	<key>StandardErrorPath</key>
	<string>` + log + `</string>
</dict>
</plist>
`
}

func plistPath() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("resolve home directory: %w", err)
	}
	return filepath.Join(home, "Library", "LaunchAgents", launchdLabel+".plist"), nil
}

func domain() string { return "gui/" + strconv.Itoa(os.Getuid()) }

// writeFileAtomic writes via a temp file in the same directory, then renames.
func writeFileAtomic(path string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".tmp-")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name()) // no-op after a successful rename
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmp.Name(), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

func runInstall(args []string) int {
	c, err := source.DefaultConfig()
	if err != nil {
		fmt.Fprintln(os.Stderr, "install:", err)
		return 1
	}
	if err := c.Save(); err != nil {
		fmt.Fprintln(os.Stderr, "install:", err)
		return 1
	}
	exe, err := os.Executable()
	if err == nil {
		exe, err = filepath.EvalSymlinks(exe)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "install: resolve executable:", err)
		return 1
	}
	path, err := plistPath()
	if err != nil {
		fmt.Fprintln(os.Stderr, "install:", err)
		return 1
	}
	// launchd opens the log file itself, so its directory must exist first.
	for _, d := range []string{filepath.Dir(path), filepath.Join(c.DataDir, "logs")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			fmt.Fprintln(os.Stderr, "install:", err)
			return 1
		}
	}
	if err := writeFileAtomic(path, []byte(plist(exe, c.DataDir))); err != nil {
		fmt.Fprintln(os.Stderr, "install: write plist:", err)
		return 1
	}
	_ = exec.Command("launchctl", "bootout", domain()+"/"+launchdLabel).Run() // not loaded yet is fine
	if out, err := exec.Command("launchctl", "bootstrap", domain(), path).CombinedOutput(); err != nil {
		fmt.Fprintf(os.Stderr, "install: launchctl bootstrap: %v: %s\n", err, out)
		return 1
	}
	fmt.Println("installed:", path)
	return runSync(nil)
}

func runUninstall(args []string) int {
	path, err := plistPath()
	if err != nil {
		fmt.Fprintln(os.Stderr, "uninstall:", err)
		return 1
	}
	_ = exec.Command("launchctl", "bootout", domain()+"/"+launchdLabel).Run() // not loaded is fine
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		fmt.Fprintln(os.Stderr, "uninstall:", err)
		return 1
	}
	c, err := source.DefaultConfig()
	if err != nil {
		fmt.Fprintln(os.Stderr, "uninstall:", err)
		return 1
	}
	fmt.Println("uninstalled; backups kept in", c.DataDir)
	return 0
}
