package source

import "errors"

// Config is resolved from the current shell environment at `seance install` and saved to config.json,
// because launchd does not see the user's shell environment variables.
type Config struct {
	ClaudeRoot string `json:"claude_root"` // ~/.claude/projects itself
	CodexRoot  string `json:"codex_root"`  // ~/.codex
	DataDir    string `json:"data_dir"`    // ~/Library/Application Support/seance
}

// DefaultConfig resolves paths from the environment (CLAUDE_CONFIG_DIR, CODEX_HOME) and $HOME.
func DefaultConfig() (Config, error) { return Config{}, errors.New("not implemented (Task 1)") }

// LoadConfig reads config.json from dataDir. A missing file wraps os.ErrNotExist.
func LoadConfig(dataDir string) (Config, error) {
	return Config{}, errors.New("not implemented (Task 1)")
}

// Save writes config.json into c.DataDir.
func (c Config) Save() error { return errors.New("not implemented (Task 1)") }

// Root returns the source root directory for h.
func (c Config) Root(h Harness) string { panic("not implemented (Task 1)") }

// BackupPath returns DataDir/backups/<h>/<rel>.
func (c Config) BackupPath(h Harness, rel string) string { panic("not implemented (Task 1)") }
