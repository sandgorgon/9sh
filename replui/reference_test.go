package replui

import (
	"flag"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/sandgorgon/9sh/kyu/eval"
)

// docs/reference.md is generated from the same tables help(name) and the
// ? screen read (eval.Docs and keybindingHelp), so it can't drift from
// them. After changing either, regenerate it:
//
//	go test ./replui -run TestReferenceDocIsCurrent -update
var updateReference = flag.Bool("update", false, "rewrite docs/reference.md")

const referencePath = "../docs/reference.md"

// referenceSections groups the reference by task. Every eval.Docs()
// entry must be in exactly one section (the test checks).
var referenceSections = []struct {
	title, intro string
	names        []string
}{
	{"Namespace and files", "Building the namespace and working with the files in it.",
		[]string{"bind", "unbind", "in_ns", "dir", "path", "join_path", "glob", "ls", "stat", "find", "cat", "write", "append", "cp", "mv", "rm", "mkdir", "rmdir", "checkout", "host_path", "source"}},
	{"Inspecting the namespace", "What is bound where, and how it got that way.",
		[]string{"binds", "bind_log", "which_bind"}},
	{"Remote hosts", "Reaching another 9sh and running things there.",
		[]string{"dial", "@host", "hosts_run"}},
	{"Running programs and jobs", "External commands, background jobs, and terminals.",
		[]string{"%cmd", "native_programs", "&", "&pty", "wait", "ps", "attach", "exit_code", "cd", "pwd", "host", "exit", "quit"}},
	{"Variables and environment", "kyu variables and the /env files.",
		[]string{"vars", "unset", "getenv", "setenv", "unsetenv"}},
	{"Data pipelines", "Working with Lists, Tables and Records through |.",
		[]string{"where", "select", "get_field", "sort_by", "group_by", "each", "take", "first", "last", "count", "skip", "reverse", "uniq", "flatten", "sum", "min", "max", "avg", "any", "all", "range", "lines", "zip", "keys", "values", "to_json", "from_json"}},
	{"Printing, strings and conversion", "Printing lines, and text, patterns, numbers and times.",
		[]string{"echo", "format", "to_str", "to_int", "to_float", "round", "split", "trim", "replace", "contains", "join", "len", "repeat", "pad_left", "pad_right", "upper", "lower", "starts_with", "ends_with", "index_of", "match", "capture", "replace_re", "format_time", "humanize_time"}},
	{"The language", "Operators, blocks, control flow and errors.",
		[]string{"operators", "{ ... }", "if", "while", "error", "help"}},
	{"Settings", "Variables 9sh reads. Defaults live in ~/.config/9/config/config.ky; change them there, in a dotfile, or at the prompt.",
		[]string{"fullscreen_programs", "history_mode", "job_output_limit", "finished_jobs_limit", "transcript_limit", "source_config", "reset_config"}},
	{"Interactive TUI", "Only in the TUI (run 9sh with no arguments in a terminal).",
		[]string{"history", "history_delete", "history_clear", "wrap"}},
}

func anchorFor(name string) string {
	switch name {
	case "%cmd":
		return "pct-cmd"
	case "&":
		return "amp"
	case "&pty":
		return "amp-pty"
	case "@host":
		return "at-host"
	case "{ ... }":
		return "closures"
	}
	return strings.ReplaceAll(name, "_", "-")
}

func renderReference() (string, error) {
	docs := map[string]eval.BuiltinDoc{}
	for _, d := range eval.Docs() {
		docs[d.Name] = d
	}
	seen := map[string]bool{}
	var b strings.Builder
	b.WriteString("# 9sh reference\n\n")
	b.WriteString("<!-- Generated from kyu/eval/docs.go and replui/help.go; don't edit by hand.\n")
	b.WriteString("     Regenerate: go test ./replui -run TestReferenceDocIsCurrent -update -->\n\n")
	b.WriteString("Every builtin, keyword and setting, grouped by task. The same text is in 9sh\n")
	b.WriteString("itself: `help(\"name\")` at the prompt, or `?` then `2` in the TUI. New to 9sh?\n")
	b.WriteString("Start with the [guide](guide.md).\n\n")
	b.WriteString("## Contents\n\n")
	for _, sec := range referenceSections {
		var links []string
		for _, n := range sec.names {
			links = append(links, fmt.Sprintf("[`%s`](#%s)", n, anchorFor(n)))
		}
		fmt.Fprintf(&b, "- **%s**: %s\n", sec.title, strings.Join(links, ", "))
	}
	b.WriteString("- **[Keys in the interactive TUI](#keys-in-the-interactive-tui)**\n")
	for _, sec := range referenceSections {
		fmt.Fprintf(&b, "\n## %s\n\n", sec.title)
		if sec.intro != "" {
			b.WriteString(sec.intro + "\n\n")
		}
		for _, n := range sec.names {
			d, ok := docs[n]
			if !ok {
				return "", fmt.Errorf("section %q lists %q, which has no eval.Docs() entry", sec.title, n)
			}
			if seen[n] {
				return "", fmt.Errorf("%q is listed in more than one section", n)
			}
			seen[n] = true
			fmt.Fprintf(&b, "<a id=\"%s\"></a>\n### %s\n\n```\n%s\n```\n\n%s\n\n", anchorFor(n), n, d.Signature, strings.ReplaceAll(d.Description, "<", "&lt;"))
		}
	}
	for _, d := range eval.Docs() {
		if !seen[d.Name] {
			return "", fmt.Errorf("%q isn't in any referenceSections entry (replui/reference_test.go)", d.Name)
		}
	}
	b.WriteString("## Keys in the interactive TUI\n\n")
	b.WriteString("Press `?` at an empty prompt to see these in 9sh.\n\n```\n")
	for _, l := range keybindingHelp {
		b.WriteString(strings.TrimRight(l, " ") + "\n")
	}
	b.WriteString("```\n")
	return b.String(), nil
}

func TestReferenceDocIsCurrent(t *testing.T) {
	want, err := renderReference()
	if err != nil {
		t.Fatal(err)
	}
	if *updateReference {
		if err := os.WriteFile(referencePath, []byte(want), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	got, err := os.ReadFile(referencePath)
	if err != nil {
		t.Fatalf("%v (generate it: go test ./replui -run TestReferenceDocIsCurrent -update)", err)
	}
	if string(got) != want {
		t.Fatal("docs/reference.md is out of date with eval.Docs()/keybindingHelp; regenerate it: go test ./replui -run TestReferenceDocIsCurrent -update")
	}
}
