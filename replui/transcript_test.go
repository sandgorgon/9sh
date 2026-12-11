package replui

import (
	"fmt"
	"strings"
	"testing"

	"github.com/sandgorgon/9sh/kyu/value"
)

func lineTexts(lines []replLine) string { return joinLineText(lines) }

func TestTailStart(t *testing.T) {
	for _, c := range []struct {
		text            string
		limit, maxBytes int
		want            string
	}{
		{"", 2, 100, ""},
		{"a\nb\n", 2, 100, "a\nb\n"},
		{"a\nb\nc\n", 2, 100, "b\nc\n"},
		{"a\nb\nc", 2, 100, "b\nc"},
		{"a\nb\n\n", 2, 100, "b\n\n"},
		{"a\nb\nc", 0, 1, "a\nb\nc"},
		{"aaaa\nbb\ncc", 9, 6, "bb\ncc"}, // bytes run out inside a line: start at the next
		{"abcdef", 9, 3, "def"},          // the last line alone is too long
		{"ab€€", 9, 4, "€"},              // never half a rune
	} {
		if got := c.text[tailStart(c.text, c.limit, c.maxBytes):]; got != c.want {
			t.Errorf("string %q limit %d/%d: %q, want %q", c.text, c.limit, c.maxBytes, got, c.want)
		}
		if got := string([]byte(c.text)[tailStart([]byte(c.text), c.limit, c.maxBytes):]); got != c.want {
			t.Errorf("bytes %q limit %d/%d: %q, want %q", c.text, c.limit, c.maxBytes, got, c.want)
		}
	}
}

func TestTrimLinesCutsOneLongStyledLine(t *testing.T) {
	ln := replLine{text: "abcdef", spans: []replSpan{{text: "ab"}, {text: "cd", style: numberStyle}, {text: "ef"}}}
	got, cut := trimLines([]replLine{{text: "old"}, ln}, 10, 3)
	if !cut || len(got) != 1 || got[0].text != "def" {
		t.Fatalf("got %+v (cut %v), want the one line def", got, cut)
	}
	if sp := got[0].spans; len(sp) != 2 || sp[0].text != "d" || sp[0].style != numberStyle || sp[1].text != "ef" {
		t.Fatalf("spans %+v, want d (keeping its style) and ef", sp)
	}
}

func TestTranscriptKeepsTheNewestLines(t *testing.T) {
	w := newTestReplWidget(t)
	w.env.Define("transcript_limit", value.Int(5))
	for i := range 20 {
		w.applyEvalResult(w.evaluate(fmt.Sprintf("%d", i)))
	}
	if got := lineTexts(w.lines); got != "15\n16\n17\n18\n19" {
		t.Fatalf("transcript %q, want the last 5 results", got)
	}
	w.env.Define("transcript_limit", value.Int(0))
	for i := range 20 {
		w.applyEvalResult(w.evaluate(fmt.Sprintf("%d", i)))
	}
	if len(w.lines) != 25 {
		t.Fatalf("%d lines with no limit, want 25", len(w.lines))
	}
}

func TestBigResultShowsItsEnd(t *testing.T) {
	for name, v := range map[string]value.Value{
		"string": value.String("1\n2\n3\n4\n"),
		"bytes":  value.Bytes("1\n2\n3\n4\n"),
	} {
		w := newTestReplWidget(t)
		w.env.Define("transcript_limit", value.Int(3))
		w.env.Define("x", v)
		w.applyEvalResult(w.evaluate("x"))
		if got := lineTexts(w.lines); got != "2\n3\n4" {
			t.Errorf("%s: %q, want the last 3 lines", name, got)
		}
	}
}

func TestOneHugeLineIsCut(t *testing.T) {
	w := newTestReplWidget(t)
	w.env.Define("x", value.Bytes(strings.Repeat("a", 3*transcriptMaxBytes)+"END"))
	w.applyEvalResult(w.evaluate("x"))
	size := 0
	for _, ln := range w.lines {
		size += len(ln.text)
	}
	if size > transcriptMaxBytes || !strings.HasSuffix(w.lines[len(w.lines)-1].text, "END") {
		t.Fatalf("transcript holds %d bytes in %d lines, want at most %d, ending in END", size, len(w.lines), transcriptMaxBytes)
	}
}

// What an evaluation prints is trimmed while it runs, not only at the
// end: a loop, or a command, can print without end.
func TestOutputLogStaysBoundedWhileItGrows(t *testing.T) {
	l := &outputLog{}
	l.start(10)
	for i := range 1000 {
		l.add(replLine{text: fmt.Sprint(i)})
		l.Bytes([]byte(fmt.Sprintf("%d\n", i)))
		if len(l.lines) > 22 {
			t.Fatalf("holding %d lines with a limit of 10", len(l.lines))
		}
	}
}

// A command's output arrives cut anywhere, and the screen can be drawn
// between any two parts of it.
func TestOutputCutAnywhereShowsTheSameLines(t *testing.T) {
	const text = "one\n\ntwo three\nlast"
	for size := 1; size <= len(text); size++ {
		for _, drawEach := range []bool{false, true} {
			w := newTestReplWidget(t)
			w.output.start(100)
			for i := 0; i < len(text); i += size {
				w.output.Bytes([]byte(text[i:min(i+size, len(text))]))
				if drawEach {
					w.showOutput()
				}
			}
			w.showOutput()
			if got := lineTexts(w.lines); got != text {
				t.Fatalf("in parts of %d (drawn after each: %v): %q, want %q", size, drawEach, got, text)
			}
		}
	}
}

func TestStderrDoesNotJoinAnUnfinishedLine(t *testing.T) {
	w := newTestReplWidget(t)
	w.output.start(100)
	w.output.Bytes([]byte("half"))
	w.output.addStderr([]byte("warning\n"))
	w.output.Bytes([]byte("rest\n"))
	w.showOutput()
	if got := lineTexts(w.lines); got != "half\nwarning\nrest" {
		t.Fatalf("%q", got)
	}
}

// Looking back through earlier output while more arrives must not move
// the view.
func TestNewOutputDoesNotMoveAScrolledView(t *testing.T) {
	w := newTestReplWidget(t)
	w.lastWidth, w.lastHeight = 20, 3
	for i := range 20 {
		w.lines = append(w.lines, replLine{text: fmt.Sprint(i)})
	}
	w.scrollOffset = 5
	before := w.visibleText()
	w.output.start(100)
	w.output.Bytes([]byte("new\nlines\n" + strings.Repeat("wrapped", 5) + "\n"))
	w.showOutput()
	if got := w.visibleText(); got != before {
		t.Fatalf("view moved from %q to %q", before, got)
	}
}

func TestPipeItemsShowOnePerLine(t *testing.T) {
	w := newTestReplWidget(t)
	w.applyEvalResult(w.evaluate(`["a", "", {n: 1}] | where { true }`))
	if got := lineTexts(w.lines); got != "a\n\n{n: 1}" {
		t.Fatalf("%q", got)
	}
	w = newTestReplWidget(t)
	w.applyEvalResult(w.evaluate(`[1, 2] | each { echo("item", _) }`))
	if got := lineTexts(w.lines); got != "item 1\nitem 2" {
		t.Fatalf("%q, want echo's lines and none for the nulls it returns", got)
	}
}
