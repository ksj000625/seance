package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"syscall"

	"github.com/ksj000625/seance/internal/restore"
)

func runResume(args []string) int {
	if len(args) != 1 {
		fmt.Fprintln(os.Stderr, "usage: seance resume <key>")
		return 2
	}
	c, db, ok := openIndex("resume")
	if !ok {
		return 1
	}
	defer db.Close()
	s, ok := resolveKey("resume", db, args[0])
	if !ok {
		return 1
	}
	if s.Harness == "claude" && s.ParentKey != "" {
		p, err := db.Session(s.ParentKey)
		if err != nil {
			fmt.Fprintln(os.Stderr, "resume: this is a subagent session; its parent session is not indexed:", err)
			return 1
		}
		ok, err := restore.Present(db, c, p)
		if err != nil {
			fmt.Fprintln(os.Stderr, "resume: this is a subagent session; checking its parent session:", err)
			return 1
		}
		if !ok {
			fmt.Fprintf(os.Stderr, "resume: this is a subagent session and its parent session file is gone; run `seance restore %s` first\n", p.NativeID)
			return 1
		}
		fmt.Fprintln(os.Stderr, "resume: this is a subagent session; resume its parent session instead:")
		fmt.Println(restore.ShellLine(p))
		return 1
	}
	// Same disk check as restore, so the two commands never point at each other.
	present, err := restore.Present(db, c, s)
	if err != nil {
		fmt.Fprintln(os.Stderr, "resume:", err)
		return 1
	}
	if !present {
		fmt.Fprintf(os.Stderr, "resume: the session file is gone; run `seance restore %s` first\n", args[0])
		return 1
	}
	line := restore.ShellLine(s)
	if s.CWD == "" {
		fmt.Fprintln(os.Stderr, "resume: no working directory recorded for this session; run this from the right directory:")
		fmt.Println(line)
		return 1
	}
	if fi, err := os.Stat(s.CWD); err != nil || !fi.IsDir() {
		fmt.Fprintf(os.Stderr, "resume: working directory %q does not exist; run this once it does:\n", s.CWD)
		fmt.Println(line)
		return 1
	}
	argv := restore.Command(s)
	bin, err := exec.LookPath(argv[0])
	if err != nil {
		fmt.Fprintln(os.Stderr, "resume:", err)
		fmt.Println(line)
		return 1
	}
	if err := os.Chdir(s.CWD); err != nil {
		fmt.Fprintln(os.Stderr, "resume:", err)
		fmt.Println(line)
		return 1
	}
	db.Close() // Exec skips deferred calls
	err = syscall.Exec(bin, argv, os.Environ())
	fmt.Fprintln(os.Stderr, "resume:", err)
	fmt.Println(line)
	return 1
}

func runRestore(args []string) int {
	if len(args) != 1 {
		fmt.Fprintln(os.Stderr, "usage: seance restore <key>")
		return 2
	}
	c, db, ok := openIndex("restore")
	if !ok {
		return 1
	}
	defer db.Close()
	s, ok := resolveKey("restore", db, args[0])
	if !ok {
		return 1
	}
	resumeID := args[0]
	if s.Harness == "claude" && s.ParentKey != "" {
		if p, err := db.Session(s.ParentKey); err == nil {
			resumeID = p.NativeID
			fmt.Fprintf(os.Stderr, "restore: this is a subagent session; restoring its parent session %s\n", p.NativeID)
		}
	}
	r, err := restore.Restore(db, c, s.Key)
	for _, p := range r.Restored {
		fmt.Println("restored", p)
	}
	for _, p := range r.Skipped {
		fmt.Println("skipped (already exists)", p)
	}
	for _, p := range r.Failed {
		fmt.Println("FAILED", p)
	}
	switch {
	case errors.Is(err, restore.ErrSourcePresent):
		fmt.Fprintf(os.Stderr, "restore: the session file still exists, resume it instead: seance resume %s\n", resumeID)
		return 1
	case errors.Is(err, restore.ErrUnsupported):
		fmt.Fprintf(os.Stderr, "restore: %v (%s)\n", err, s.Harness)
		return 1
	case err != nil:
		fmt.Fprintln(os.Stderr, "restore:", err)
		if len(r.Failed) > 0 {
			fmt.Fprintln(os.Stderr, "restore: fix the cause and rerun; files already restored are skipped")
		}
		return 1
	}
	fmt.Println("resume with:")
	fmt.Println(r.ResumeLine)
	return 0
}
