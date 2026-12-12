// Package config loads 9sh's own settings file, ~/.config/9/config/
// config.ky, as an ordinary kyu script run directly against the shell's
// shared global Env — the same mechanism package dotfiles already uses
// for ~/.config/9/ns/common.ky. Unlike dotfiles (namespace-recipe
// scripts: bind rules, aliases, env defaults), this is for 9sh's own
// settings, starting with fullscreen_programs (see
// kyu/eval/fullscreen.go) — but it's still just kyu code, evaluated the
// same way, not a second declarative format.
//
// Deliberately a dedicated subdirectory of ~/.config/9, sibling to ns/
// and session/, rather than reusing either: binding it into the
// namespace at /config (see cmd/9sh's bootstrap) shouldn't also expose
// dotfiles or session history there.
package config

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/sandgorgon/9sh/kyu/eval"
	"github.com/sandgorgon/9sh/kyu/parser"
)

// defaultConfig is written to config.ky on first run only — never
// overwrites an existing file, matching dotfiles' own graceful-
// degradation posture for optional, user-owned config. The list is a
// starting point, not a fixed set: it's an ordinary kyu variable, so
// common.ky/hosts/<host>.ky (loaded after this — see cmd/9sh's
// bootstrap) can extend or replace it, and the user can edit config.ky
// directly.
//
// native_programs (see kyu/eval's Env.IsNativeProgram) names external
// programs that are themselves namespace-aware — 9ed (a segmented TUI
// editor, github.com/sandgorgon/9ed) was the first and the seed reason
// this list exists at all; 9vcs (github.com/sandgorgon/9vcs, its `-C
// <path>` flag) is the second, as of its own v0.1.7. Listed here:
// callable bareword, no % sigil, and namespace-only Path arguments are
// passed through as literal path text, untouched, rather than %cmd's
// ordinary checkout-and-error guard — each dials 9sh's namespace socket
// itself and resolves the path on its own. Orthogonal to
// fullscreen_programs (one controls terminal ownership, the other
// prefix-free calling + namespace-path handling) — 9ed genuinely needs
// both, since it's a terminal-owning TUI editor that's also
// namespace-aware; 9vcs is an ordinary CLI, so it only needs this one.
//
// job_output_limit is how many bytes of its recent output /jobs keeps for
// each job (what a pipe or a variable gets is always whole), and
// finished_jobs_limit how many finished jobs stay in /jobs (older
// ones leave the listing). 0 means no limit for either. Both are read
// after every evaluation (kyu/eval's syncJobLimits), so a change takes
// effect at the next prompt. A config.ky written before these existed
// doesn't list them, and gets the same defaults (job.DefaultOutputLimit,
// job.DefaultFinishedLimit).
//
// transcript_limit is how many lines the TUI's transcript keeps (see
// replui/transcript.go); older ones are dropped. 0 means no limit.
//
// history_mode (see kyu/eval's Env.HistoryAccess, replui/kyurepl.go's
// historyUnique) controls how the TUI's REPL recall history (Up/Down,
// Ctrl-R) grows: "all" keeps every submission, duplicates included;
// "unique" removes any earlier occurrence of an identical line before
// appending it, so history never holds two copies of the same command.
// Seeded explicitly (rather than left to code's own "unset means all"
// default) so it shows up in a fresh config.ky as something to flip,
// the same discoverability reasoning fullscreen_programs/
// native_programs already get.
const defaultConfig = `fullscreen_programs := ["vim", "vi", "nvim", "emacs", "top", "htop", "less", "man", "ssh", "nano", "mutt", "9ed"]
native_programs := ["9ed", "9vcs"]
history_mode := "all"
job_output_limit := 1048576
finished_jobs_limit := 100
transcript_limit := 10000
`

// Dir returns this install's settings directory, ~/.config/9/config —
// matching 9auth's identity, dotfiles' ns/ repo, and Phase 4's session
// repo, all anchored at ~/.config/9.
func Dir() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".config", "9", "config"), nil
}

// file returns config.ky's full path under Dir().
func file() (string, error) {
	dir, err := Dir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "config.ky"), nil
}

// EnsureDefault creates Dir() if missing and seeds it with defaultConfig
// if config.ky doesn't already exist there. Never overwrites an
// existing file — a fresh install gets sensible defaults, an existing
// one is left exactly as the user last edited it.
func EnsureDefault() error {
	dir, err := Dir()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0755); err != nil {
		return err
	}
	path, err := file()
	if err != nil {
		return err
	}
	if _, err := os.Stat(path); err == nil {
		return nil // already exists -- leave it alone
	} else if !os.IsNotExist(err) {
		return err
	}
	return os.WriteFile(path, []byte(defaultConfig), 0644)
}

// Load runs config.ky against env, the same way dotfiles.Load runs
// common.ky — a missing file is a no-op (shouldn't happen once
// EnsureDefault has run, but this doesn't assume it always has: bare
// eval-package tests and other callers may skip EnsureDefault
// entirely). A file that exists but fails to parse or run is reported
// as one warning and skipped, never fatal to starting the shell —
// matching dotfiles.Load's own posture for an optional feature.
func Load(env *eval.Env) {
	path, err := file()
	if err != nil {
		return
	}
	src, err := os.ReadFile(path)
	if err != nil {
		if !os.IsNotExist(err) {
			fmt.Fprintf(os.Stderr, "9sh: reading %s: %v\n", path, err)
		}
		return
	}
	// Same native-program lookup dotfiles.Load and source() use, so a
	// native program bareword parses the same in config.ky as anywhere
	// else. Any native_programs the file itself defines only take effect
	// for what runs after it, as in dotfiles.
	p := parser.New(string(src), parser.WithNativeProgramLookup(func(name string) bool {
		return eval.IsNativeProgram(env, name)
	}))
	prog := p.ParseProgram()
	if errs := p.Errors(); len(errs) > 0 {
		fmt.Fprintf(os.Stderr, "9sh: %s:\n", path)
		for _, e := range errs {
			fmt.Fprintln(os.Stderr, " ", e)
		}
		return
	}
	if _, err := eval.Eval(prog, env); err != nil && !eval.IsExit(err) { // exit() ends just this file
		fmt.Fprintf(os.Stderr, "9sh: %s: %v\n", path, err)
	}
}
