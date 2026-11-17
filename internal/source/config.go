package source

import "errors"

// Config is resolved from the current shell environment at `seance install` and saved to config.json,
// because launchd does not see the user's shell environment variables.
type Config struct {
	ClaudeRoot string `json:"claude_root"` // ~/.claude/projects itself
	CodexRoot  string `json:"codex_root"`  // ~/.codex
	DataDir    string `json:"data_dir"`    // ~/Library/Application Support/seance
}

func DefaultConfig() (Config, error) { return Config{}, errors.New("not implemented (Task 1)") }
func LoadConfig(dataDir string) (Config, error) {
	return Config{}, errors.New("not implemented (Task 1)")
}
func (c Config) Save() error                             { return errors.New("not implemented (Task 1)") }
func (c Config) Root(h Harness) string                   { panic("not implemented (Task 1)") }
func (c Config) BackupPath(h Harness, rel string) string { panic("not implemented (Task 1)") }
