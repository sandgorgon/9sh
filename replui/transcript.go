package replui

import (
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/sandgorgon/9sh/kyu/eval"
	"github.com/sandgorgon/9sh/kyu/value"
)

// The transcript is bounded two ways: by lines (transcript_limit) and,
// since one line can be any length, by the bytes of text those lines
// hold. Paint lays out the whole transcript on every redraw, so this
// bounds that work as well as memory. transcript_limit 0 turns both off.
const transcriptMaxBytes = 2 << 20

func (w *kyuReplWidget) transcriptLimit() int {
	if w.env == nil {
		return eval.DefaultTranscriptLimit
	}
	return eval.TranscriptLimit(w.env)
}

// appendTranscript adds lines to the transcript and drops the oldest
// ones past its limit. scrollOffset counts from the bottom, so dropping
// from the top doesn't move the view.
func (w *kyuReplWidget) appendTranscript(lines []replLine) {
	w.lines, _ = trimLines(append(w.lines, lines...), w.transcriptLimit(), transcriptMaxBytes)
}

// outputLog carries what an evaluation prints from the goroutine running
// it to the screen, while it runs: evaluate adds to it, and each Paint
// takes what came since the last one (showOutput). In between it keeps
// no more than the transcript could hold, so a command printing faster
// than the screen is drawn costs nothing more: what is dropped here
// would have scrolled out of the transcript anyway.
type outputLog struct {
	mu    sync.Mutex
	lines []replLine
	limit int // transcript_limit; 0 = keep everything
	bytes int // text held in lines

	// A command's output arrives cut anywhere. open says the last line
	// hasn't ended yet, so the next bytes go on it; joins says the first
	// line goes on the last one already taken.
	open, joins bool
}

// start readies l for an evaluation.
func (l *outputLog) start(limit int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.limit = limit
	l.open, l.joins = false, false
}

// add adds whole lines.
func (l *outputLog) add(lines ...replLine) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.open = false
	l.addLocked(lines)
}

func (l *outputLog) addLocked(lines []replLine) {
	l.lines = append(l.lines, lines...)
	for _, ln := range lines {
		l.bytes += len(ln.text)
	}
	// Trimming at twice the limits, not at every line past them, keeps
	// the cost of each add constant on average.
	if l.limit > 0 && (len(l.lines)/2 > l.limit || l.bytes > 2*transcriptMaxBytes) {
		var cut bool
		if l.lines, cut = trimLines(l.lines, l.limit, transcriptMaxBytes); cut {
			l.joins = false
		}
		l.bytes = 0
		for _, ln := range l.lines {
			l.bytes += len(ln.text)
		}
	}
}

// Bytes implements eval.Output: the next part of a command's output.
func (l *outputLog) Bytes(p []byte) {
	if len(p) == 0 {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if start := tailStart(p, l.limit, transcriptMaxBytes); start > 0 {
		p = p[start:]
		l.open = false
	}
	ended := p[len(p)-1] == '\n'
	rows := strings.Split(strings.TrimSuffix(string(p), "\n"), "\n")
	if l.open {
		if n := len(l.lines); n > 0 {
			l.lines[n-1].text += rows[0]
			l.bytes += len(rows[0])
			rows = rows[1:]
		} else {
			l.joins = true
		}
	}
	lines := make([]replLine, len(rows))
	for i, row := range rows {
		lines[i] = replLine{text: row, style: resultStyle}
	}
	l.open = !ended
	l.addLocked(lines)
}

// Item implements eval.Output: the next value of a pipe, on a line of
// its own. Null, which is what echo returns, isn't shown, as at the
// prompt.
func (l *outputLog) Item(v value.Value) {
	if v.Kind() == "null" {
		return
	}
	if lines := l.render(v); len(lines) > 0 {
		l.add(lines...)
	} else {
		l.add(replLine{style: resultStyle}) // an empty line of text is a line
	}
}

// addStderr adds lines from a command's stderr.
func (l *outputLog) addStderr(p []byte) {
	if start := tailStart(p, l.limit, transcriptMaxBytes); start > 0 {
		p = p[start:]
	}
	l.add(textLines(string(p), resultStyle)...)
}

// addValue adds an evaluation's result (see resultLines).
func (l *outputLog) addValue(v value.Value) { l.add(l.render(v)...) }

// render is resultLines, with a text cut down to what the transcript can
// hold before it is split into lines, which can take many times its own
// memory, and copied, so the lines don't keep all of it.
func (l *outputLog) render(v value.Value) []replLine {
	switch b := v.(type) {
	case value.String:
		if start := tailStart(string(b), l.limit, transcriptMaxBytes); start > 0 {
			v = value.String(strings.Clone(string(b[start:])))
		}
	case value.Bytes:
		if start := tailStart([]byte(b), l.limit, transcriptMaxBytes); start > 0 {
			v = b[start:]
		}
	}
	return resultLines(v)
}

// take returns what was added since the last take. joins says the first
// line goes on the end of the last one returned before.
func (l *outputLog) take() (lines []replLine, joins bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	lines, joins = l.lines, l.joins
	l.lines, l.bytes, l.joins = nil, 0, false
	return lines, joins
}

// showOutput moves what the running evaluation printed into the
// transcript. While the view is scrolled up it stays where it is, with
// the new lines added below.
func (w *kyuReplWidget) showOutput() {
	lines, joins := w.output.take()
	if len(lines) == 0 {
		return
	}
	if n := len(w.lines); joins && n > 0 {
		w.lines[n-1].text += lines[0].text
		lines = lines[1:]
	}
	if w.scrollOffset > 0 {
		w.scrollOffset += len(layoutRows(lines, w.lastWidth, !w.noWrap))
	}
	w.appendTranscript(lines)
}

// tailStart is the offset where the last limit lines of text begin, or
// later if those hold more than maxBytes: then it's the first line start
// within maxBytes of the end, or, when the last line alone is longer,
// a point inside that line. 0 means all of it fits (or limit is 0).
func tailStart[T string | []byte](text T, limit, maxBytes int) int {
	if limit <= 0 {
		return 0
	}
	end := len(text)
	if end > 0 && text[end-1] == '\n' {
		end-- // ends the last line rather than starting another
	}
	lines, lineStart := 0, -1
	for i := end - 1; i >= 0; i-- {
		if end-i > maxBytes {
			if lineStart >= 0 {
				return lineStart
			}
			return runeStart(text, i+1)
		}
		if text[i] == '\n' {
			lines++
			lineStart = i + 1
			if lines == limit {
				return lineStart
			}
		}
	}
	return 0
}

// runeStart moves i forward past the rest of a rune it falls inside.
func runeStart[T string | []byte](text T, i int) int {
	for n := 0; n < utf8.UTFMax-1 && i < len(text) && !utf8.RuneStart(text[i]); n++ {
		i++
	}
	return i
}

// trimLines keeps the last lines that fit in limit lines and maxBytes of
// text, reporting whether it dropped anything. The last line always
// stays, cut to its end if it's longer than maxBytes by itself. limit 0
// keeps everything. The kept lines are copied to a new slice so the
// dropped ones are freed.
func trimLines(lines []replLine, limit, maxBytes int) ([]replLine, bool) {
	if limit <= 0 || len(lines) == 0 {
		return lines, false
	}
	start, size := len(lines), 0
	for start > 0 && len(lines)-start < limit {
		size += len(lines[start-1].text)
		if size > maxBytes {
			break
		}
		start--
	}
	switch start {
	case 0:
		return lines, false
	case len(lines):
		return []replLine{lineTail(lines[start-1], maxBytes)}, true
	}
	return append([]replLine(nil), lines[start:]...), true
}

// lineTail cuts ln down to about its last maxBytes bytes of text, its
// spans along with it.
func lineTail(ln replLine, maxBytes int) replLine {
	drop := runeStart(ln.text, max0(len(ln.text)-maxBytes))
	out := replLine{text: strings.Clone(ln.text[drop:]), style: ln.style}
	for _, sp := range ln.spans {
		if drop >= len(sp.text) {
			drop -= len(sp.text)
			continue
		}
		out.spans = append(out.spans, replSpan{text: strings.Clone(sp.text[drop:]), style: sp.style})
		drop = 0
	}
	return out
}
