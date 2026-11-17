package parse

import "errors"

// Thread is a row of the threads table in Codex state_N.sqlite. Opened read-only (?mode=ro) only.
type Thread struct {
	ID, Title, FirstUserMessage, CWD, RolloutPath string
}

func CodexThreads(codexRoot string) (map[string]Thread, error) {
	return nil, errors.New("not implemented (Task 6)")
}

func CodexHistoryItems(codexRoot string) (map[string]int, error) {
	return nil, errors.New("not implemented (Task 6)")
}
