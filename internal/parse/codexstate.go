package parse

import "errors"

// Thread is a row of the threads table in Codex state_N.sqlite. Opened read-only (?mode=ro) only.
type Thread struct {
	ID, Title, FirstUserMessage, CWD, RolloutPath string
}

// CodexThreads reads the threads table from the highest-numbered state_N.sqlite. Missing or unreadable DBs yield an empty map.
func CodexThreads(codexRoot string) (map[string]Thread, error) {
	return nil, errors.New("not implemented (Task 6)")
}

// CodexHistoryItems counts thread_items per thread in thread_history_N.sqlite, for source-of-truth drift detection.
func CodexHistoryItems(codexRoot string) (map[string]int, error) {
	return nil, errors.New("not implemented (Task 6)")
}
