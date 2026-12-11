# Design: pipes that stream

Status: implemented. This records why pipes work the way they do. It broke
some things on purpose; 9sh is still evolving, and kept no compatibility
modes. The code is in `kyu/eval/stream.go` (the evaluator's side),
`streamfuncs.go` (the list functions), `command.go` (a command in a pipe)
and `job/capture.go` (the job's side).

## Why

Before, `a | f` ran `a` to its end, held the whole result in memory, and
then called `f` with it. So:

- `%yes | %head` never started `%head`, and filled memory instead;
- `%make` showed nothing until it finished;
- `/jobs` held everything every command printed, because that is where
  9sh read the result back from.

Now items move through a pipe one at a time, as they are
produced:

```
%yes | %head
%tail "-f" "app.log" | where { _ | contains("ERROR") }
%cat "huge.log" | lines | take(5)
```

## The rules

1. **A pipe passes items along as they arrive.** Every stage is active at
   the same time.
2. **A stream exists only inside a pipe.** Whatever keeps the result
   collects it into an ordinary value: `x := ...`, a list element, a
   record field, a function argument, a block's result. There is no
   stream value to hold, so there is no way to use one twice. The one
   exception is `@host { ... } | f`: the block's last pipe becomes part of
   the outer one, so a log can be followed on another machine.
3. **A pipe that nobody keeps runs to its end, holding nothing.** At the
   prompt its items are shown as they arrive. As a statement in a script
   or loop it runs for its effects.
4. **A stage that has enough stops the ones before it.** `take(5)` ends
   the pipe after five items, and a command still writing is told to
   stop, as `head` does in any shell.
5. **`/jobs` shows a command's recent output, never all of it.** The
   complete output goes only where it was sent.

`x := %yes` still fills memory: rule 2, and it's what was asked for.

## What each function does with a stream

| Kind | Functions | Memory |
|---|---|---|
| Passes items on | `where`, `each`, `select`, `take`, `skip`, `flatten` | one item |
| Passes items on, remembers what it saw | `uniq` | the distinct items |
| Reads it all, keeps a running result | `sum`, `count`, `min`, `max`, `avg`, `last` | one item |
| Can stop early | `first`, `any`, `all`, `take` | one item |
| Needs everything first | `sort_by`, `group_by`, `reverse`, `join` | all of it |
| Anything else, including your own functions | | all of it (rule 2) |

`range`, `cat` and `find` become sources that produce as they are read.

Your own function in a pipe, `%cmd | myfunc`, receives a collected value,
so it can use its parameter as often as it likes. It also means an
endless stream never reaches it. Letting such a function opt into
streaming can come later.

## Commands and text

A command produces bytes, not items, and kyu's list functions refuse
bytes before this (`%seq "1" "4" | sum` was an error).

- **Bytes into a list function arrive as lines,** each a String without
  its newline. So `%ls | where { _ | contains("go") }` just works.
- **`lines` does the same by name,** for use elsewhere.
- **Bytes into another command stay bytes,** untouched.
- **Items into a command** are written as text, one per line, as now.

Lines are Strings, so adding numbers is `%seq "1" "4" | each(to_int) | sum`.

## Errors

- **A stage that can't start** (no such command) makes the whole pipe
  that error. Before, the message was sometimes passed on as if it were
  data: `%nosuchcmd | to_str` gave a string.
- **An error part way through** ends the pipe and stops every command in
  it. If the result was being collected, the result is the error, never
  a part of the data. If it was being shown, what was already shown
  stays, followed by the error.
- **An error value as one item** is an ordinary item, as now:
  `each(to_int)` over a bad line gives an error for that line only.
- **A nonzero exit is not an error,** as now. `exit_code()` is the last
  command's in the pipe.

## Visible changes

- Side effects interleave. With `echo` in two stages, the order was
  `each 1, each 2, where 1, where 2`; it becomes
  `each 1, where 1, each 2, where 2`.
- If a block fails on the third item, the first two have already gone
  through the later stages.
- `j := %cmd &` and then `j.stdout` gives only recent output.

## How it works

### Inside kyu: one evaluator, pulling

The last stage asks the one before it for an item, and so on up to the
source. All kyu code in a pipe runs on the one evaluating goroutine, as
now, because much of 9sh assumes a single evaluation at a time. Only
commands run alongside it.

One thing needs care. In `%tail "-f" "log" | each { ... } | %grep "x" | each { ... }`
the evaluator has to feed `%grep` and also read from it. If it simply
waits for the next line of the log, output `%grep` already produced sits
unseen. So asking for an item must be able to answer "nothing yet", and
the evaluator then waits for whichever command is ready first.

`%a | %b` with no kyu between them doesn't involve the evaluator: bytes
are copied straight across.

### Commands: capture

A job in a pipe is started in *capture* mode, chosen before it starts the
way `&pty` is now: 9sh writes `capture` to its `ctl`, then reads two new
files, `capture` (stdout) and `capture_err` (stderr).

Capture differs from `stdout` in what happens when the reader is slow.
The job holds a fixed amount of unread output (1 MiB, say). When that is
full, 9sh stops taking output from the command, its pipe fills, and the
command waits. Nothing is dropped and nothing piles up.

A 9P read carries an offset, so reading at offset N already says that
everything before N has arrived. No new message is needed, and `@host`
commands work the same way.

These are separate files because the job has to know which reader it is
waiting for. Someone looking at `stdout` in 9mux must not use up output
that the pipe hasn't received.

### Rules that prevent a hang

Each of these is a possible deadlock, and each needs a test:

- read a command's stdout and stderr at the same time;
- start reading a command's output before writing its input;
- have Ctrl+C ready before writing any input, and have it stop every
  command in the pipe;
- killing a job releases a blocked write;
- closing a capture stops the command (rule 4), and losing the
  connection to a `@host` counts as closing it;
- the end of a job leaves unread output in place until it is read or
  the capture is closed;
- however a pipe ends, every stage is closed, and no command is left
  running.

### Recent output

Every job keeps the last part of its stdout and stderr, as `&pty` jobs
already do (`growBuf.setLimit`). One setting, `job_output_limit` (1 MiB),
replaces `pty_output_limit`.

`j.stdout` returns the part that is kept, and `j.status.output_start` is
above 0 when that isn't all of it. A reader of `/jobs/N/stdout` that
starts at offset 0 gets the kept part from its start, rather than an
error. One that starts elsewhere, as `attach` does, still uses absolute
offsets.

Kyu code in the background returns its result only through `j.stdout`.
Going over the limit there makes the job fail with a clear message, since
that output is the result itself.

### The prompt

The evaluator adds output to a buffer as it comes, bounded like the
transcript itself, and each redraw takes what is there. So a fast command
doesn't cause a redraw per line.

## Decisions

1. **Bytes turn into lines by themselves in a list function.** It's what
   people mean nearly every time. The alternative was to require
   `| lines`, which is more explicit.
2. **The prompt shows a pipe's items one per line,** for any pipe:
   `[1, 2, 3] | each { _ * 2 }` shows three lines, not `[2, 4, 6]`. A plain
   value, `x`, still shows as it did.
3. **An earlier command's failure goes unnoticed,** as in bash:
   `%a | %b` hides `%a`'s exit code. A function returning every exit code
   in the pipe could come later.
