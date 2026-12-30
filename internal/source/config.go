package source

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
)

const configFile = "config.json"

// Config is resolved from the current shell environment at `seance install` and saved to config.json,
// because launchd does not see the user's shell environment variables.
type Config struct {
	ClaudeRoot string `json:"claude_root"` // ~/.claude/projects itself
	CodexRoot  string `json:"codex_root"`  // ~/.codex
	DataDir    string `json:"data_dir"`    // ~/Library/Application Support/seance
}

// DefaultConfig resolves paths from the environment (CLAUDE_CONFIG_DIR, CODEX_HOME) and $HOME.
func DefaultConfig() (Config, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return Config{}, fmt.Errorf("resolve home directory: %w", err)
	}
	c := Config{
		ClaudeRoot: filepath.Join(home, ".claude", "projects"),
		CodexRoot:  filepath.Join(home, ".codex"),
		DataDir:    filepath.Join(home, "Library", "Application Support", "seance"),
	}
	if d := os.Getenv("CLAUDE_CONFIG_DIR"); d != "" {
		c.ClaudeRoot = filepath.Join(d, "projects")
	}
	if d := os.Getenv("CODEX_HOME"); d != "" {
		c.CodexRoot = filepath.Clean(d)
	}
	return c, nil
}

// LoadConfig reads config.json from dataDir. A missing file wraps os.ErrNotExist.
func LoadConfig(dataDir string) (Config, error) {
	path := filepath.Join(dataDir, configFile)
	b, err := os.ReadFile(path)
	if err != nil {
		return Config{}, fmt.Errorf("read config %s: %w", path, err)
	}
	var c Config
	if err := json.Unmarshal(b, &c); err != nil {
		return Config{}, fmt.Errorf("parse config %s: %w", path, err)
	}
	return c, nil
}

// Save writes config.json into c.DataDir, creating it (or tightening an existing one) as 0700:
// the backups and state.db hold whole conversations.
func (c Config) Save() error {
	if err := os.MkdirAll(c.DataDir, 0o700); err != nil {
		return fmt.Errorf("create data dir %s: %w", c.DataDir, err)
	}
	if err := os.Chmod(c.DataDir, 0o700); err != nil {
		return fmt.Errorf("restrict data dir %s: %w", c.DataDir, err)
	}
	b, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return fmt.Errorf("encode config: %w", err)
	}
	// Temp file in the same directory, fsync, then rename: config.json is never half-written.
	tmp, err := os.CreateTemp(c.DataDir, configFile+".tmp-")
	if err != nil {
		return fmt.Errorf("create temp config: %w", err)
	}
	defer os.Remove(tmp.Name()) // no-op after a successful rename
	if _, err := tmp.Write(append(b, '\n')); err != nil {
		tmp.Close()
		return fmt.Errorf("write temp config: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return fmt.Errorf("sync temp config: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close temp config: %w", err)
	}
	dst := filepath.Join(c.DataDir, configFile)
	if err := os.Rename(tmp.Name(), dst); err != nil {
		return fmt.Errorf("rename config to %s: %w", dst, err)
	}
	return nil
}

// Root returns the source root directory for h.
func (c Config) Root(h Harness) string {
	switch h {
	case Claude:
		return c.ClaudeRoot
	case Codex:
		return c.CodexRoot
	}
	panic("unknown harness: " + string(h))
}

// BackupPath returns DataDir/backups/<h>/<rel>.
func (c Config) BackupPath(h Harness, rel string) string {
	return filepath.Join(c.DataDir, "backups", string(h), filepath.FromSlash(rel))
}
