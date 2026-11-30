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
	_, db, ok := openIndex("resume")
	if !ok {
		return 1
	}
	defer db.Close()
	s, ok := resolveKey("resume", db, args[0])
	if !ok {
		return 1
	}
	line := restore.ShellLine(s)
	if !s.SourcePresent {
		fmt.Fprintf(os.Stderr, "resume: the session file is gone; run `seance restore %s` first\n", args[0])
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
	r, err := restore.Restore(db, c, s.Key)
	for _, p := range r.Restored {
		fmt.Println("restored", p)
	}
	for _, p := range r.Skipped {
		fmt.Println("skipped (already exists)", p)
	}
	switch {
	case errors.Is(err, restore.ErrSourcePresent):
		fmt.Fprintf(os.Stderr, "restore: the session file still exists, resume it instead: seance resume %s\n", args[0])
		return 1
	case errors.Is(err, restore.ErrUnsupported):
		fmt.Fprintf(os.Stderr, "restore: %v (%s)\n", err, s.Harness)
		return 1
	case err != nil:
		fmt.Fprintln(os.Stderr, "restore:", err)
		return 1
	}
	fmt.Println("resume with:")
	fmt.Println(r.ResumeLine)
	return 0
}
