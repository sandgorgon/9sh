# 9sh reference

<!-- Generated from kyu/eval/docs.go and replui/help.go; don't edit by hand.
     Regenerate: go test ./replui -run TestReferenceDocIsCurrent -update -->

Every builtin, keyword and setting, grouped by task. The same text is in 9sh
itself: `help("name")` at the prompt, or `?` then `2` in the TUI. New to 9sh?
Start with the [guide](guide.md).

## Contents

- **Namespace and files**: [`bind`](#bind), [`unbind`](#unbind), [`in_ns`](#in-ns), [`dir`](#dir), [`path`](#path), [`join_path`](#join-path), [`glob`](#glob), [`ls`](#ls), [`stat`](#stat), [`find`](#find), [`cat`](#cat), [`write`](#write), [`append`](#append), [`cp`](#cp), [`mv`](#mv), [`rm`](#rm), [`mkdir`](#mkdir), [`rmdir`](#rmdir), [`checkout`](#checkout), [`host_path`](#host-path), [`source`](#source)
- **Inspecting the namespace**: [`binds`](#binds), [`bind_log`](#bind-log), [`which_bind`](#which-bind)
- **Remote hosts**: [`dial`](#dial), [`@host`](#at-host), [`hosts_run`](#hosts-run)
- **Running programs and jobs**: [`%cmd`](#pct-cmd), [`native_programs`](#native-programs), [`&`](#amp), [`&pty`](#amp-pty), [`wait`](#wait), [`ps`](#ps), [`attach`](#attach), [`exit_code`](#exit-code), [`cd`](#cd), [`pwd`](#pwd), [`host`](#host), [`exit`](#exit), [`quit`](#quit)
- **Variables and environment**: [`vars`](#vars), [`unset`](#unset), [`getenv`](#getenv), [`setenv`](#setenv), [`unsetenv`](#unsetenv)
- **Data pipelines**: [`where`](#where), [`select`](#select), [`get_field`](#get-field), [`sort_by`](#sort-by), [`group_by`](#group-by), [`each`](#each), [`take`](#take), [`first`](#first), [`last`](#last), [`count`](#count), [`skip`](#skip), [`reverse`](#reverse), [`uniq`](#uniq), [`flatten`](#flatten), [`sum`](#sum), [`min`](#min), [`max`](#max), [`avg`](#avg), [`any`](#any), [`all`](#all), [`range`](#range), [`lines`](#lines), [`zip`](#zip), [`keys`](#keys), [`values`](#values), [`to_json`](#to-json), [`from_json`](#from-json)
- **Printing, strings and conversion**: [`echo`](#echo), [`format`](#format), [`to_str`](#to-str), [`to_int`](#to-int), [`to_float`](#to-float), [`round`](#round), [`split`](#split), [`trim`](#trim), [`replace`](#replace), [`contains`](#contains), [`join`](#join), [`len`](#len), [`repeat`](#repeat), [`pad_left`](#pad-left), [`pad_right`](#pad-right), [`upper`](#upper), [`lower`](#lower), [`starts_with`](#starts-with), [`ends_with`](#ends-with), [`index_of`](#index-of), [`match`](#match), [`capture`](#capture), [`replace_re`](#replace-re), [`format_time`](#format-time), [`humanize_time`](#humanize-time)
- **The language**: [`operators`](#operators), [`{ ... }`](#closures), [`if`](#if), [`while`](#while), [`error`](#error), [`help`](#help)
- **Settings**: [`fullscreen_programs`](#fullscreen-programs), [`history_mode`](#history-mode), [`job_output_limit`](#job-output-limit), [`finished_jobs_limit`](#finished-jobs-limit), [`transcript_limit`](#transcript-limit), [`source_config`](#source-config), [`reset_config`](#reset-config)
- **Interactive TUI**: [`history`](#history), [`history_delete`](#history-delete), [`history_clear`](#history-clear), [`wrap`](#wrap)
- **[Keys in the interactive TUI](#keys-in-the-interactive-tui)**

## Namespace and files

Building the namespace and working with the files in it.

<a id="bind"></a>
### bind

```
bind SRC, DST[, before|after|replace][, ro]
```

Grafts SRC onto the namespace at DST — a Path, a namespace-union expression (a + b), or a MountHandle from dial()/dir(). Optional trailing words: a disposition (before/after/replace) and/or ro, which makes writes through this bind fail (the same tree bound elsewhere stays writable). A statement, not a function; comma-separated, not space-separated.

<a id="unbind"></a>
### unbind

```
unbind DST
```

Clears whatever's bound at DST. Unbinding somewhere nothing is bound is an error, unlike unsetenv's forgiving convention.

<a id="in-ns"></a>
### in_ns

```
in_ns { ... }
```

Runs the block against a private copy of the namespace — binds and unbinds inside it don't leak out, and everything already bound is visible inside (Plan 9's rfork). The original is restored however the block ends. A bind is a view, so writes through a shared directory still reach it; a background job started inside keeps the job it was given. The block's last value is its value.

<a id="dir"></a>
### dir

```
dir(path)
```

dial's local sibling: wraps an arbitrary absolute host directory into a bindable MountHandle. Requires an absolute path.

<a id="path"></a>
### path

```
path(str)
```

Converts a String to a Path — the explicit way to use dynamically-built path text (format(...), split/join, ...) with bind/checkout/stat/join_path, which all require an actual Path. Requires an absolute string.

<a id="join-path"></a>
### join_path

```
join_path(base, ...segments)
```

Builds a Path from an already-fully-qualified base Path plus string segments — cuts repetition without introducing a namespace cwd (kyu deliberately has none). `base + "segment"` does the same for one segment (`/n + name`); the Path goes on the left, and a Path on the right means namespace union instead.

<a id="glob"></a>
### glob

```
glob(pattern)
```

Matches namespace entries in one directory against pattern's final segment (*, ?, [...] glob syntax). Returns a List of Path. No recursive **, no cwd to resolve a relative pattern against.

<a id="ls"></a>
### ls

```
ls(pattern)
```

glob's metadata-bearing sibling: same matching, but returns a Table (Record fields: path, name, size, is_dir, mode, mtime, atime, uid, gid, dev) instead of bare Paths.

<a id="stat"></a>
### stat

```
stat(path)
```

One Path's real metadata (the same fields ls returns) as a single Record. dev is the id of the bound layer serving the file (0 for a synthetic directory) — match it against binds() or which_bind().

<a id="find"></a>
### find

```
find(dir, pattern)
```

glob's recursive sibling: walks every subdirectory beneath dir, matching pattern against each entry's base name at every depth. Returns a List of Path, both files and directories eligible, directory by directory in name order. At the start of a pipe, matches go on as they're found, so find(/code, "*.go") | first stops looking after one.

<a id="cat"></a>
### cat

```
cat(path)
```

Reads one namespace file's whole content back as a String, pipeable into split/trim/contains/etc. No checkout() round trip needed for namespace-only files (/env, /jobs). Into a list function it goes line by line without reading the whole file first: cat(/local/big.log) | where { _ | contains("error") } | take(5).

<a id="write"></a>
### write

```
write(path, str)
```

Replaces a namespace file's content with a String, creating it (in an existing directory) if needed — cat's write-side counterpart. Any failure is an ErrorVal.

<a id="append"></a>
### append

```
append(path, str)
```

Adds a String to the end of a namespace file, creating it if needed. Needs a file server that reports a real length (every real directory does).

<a id="cp"></a>
### cp

```
cp(src, dst)
```

Copies src's content to dst — both ordinary namespace Paths, so a real OS file, a remote /n/host mount, or anything else bound in can be either side. If dst is an existing directory the copy goes into it, as with Unix cp: cp(/f, /d) writes /d/f. Otherwise, for a regular file, dst may be an existing file (overwritten) or a new name at an existing directory level. A directory src is copied as a full recursive tree to a fresh destination — one that already has that name is refused (no merge), and a directory can't be copied into itself.

<a id="mv"></a>
### mv

```
mv(src, dst)
```

Moves/renames src to dst. A real in-place rename (no content copied) when src and dst share the same parent directory — works for a directory src too, since it's a metadata-only rename. Otherwise falls back to copy-then-remove (a recursive tree copy for a directory src). If dst is an existing directory the move goes into it, as with Unix mv: mv(/a/f, /d) moves it to /d/f. Same restrictions as cp for a directory: the destination name must be fresh, and a directory can't be moved into itself; moving a file onto itself (mv(/d/f, /d)) is refused rather than deleting it.

<a id="rm"></a>
### rm

```
rm(path)
```

Removes one namespace file — works anywhere cp's dst does (a real OS file, a remote /n/host mount, ...). path must be a regular file; use rmdir for a directory.

<a id="mkdir"></a>
### mkdir

```
mkdir(path)
```

Creates path, creating any missing intermediate directories along the way (mkdir -p semantics). A no-op if path already exists as a directory; an ErrorVal if any component exists as something else.

<a id="rmdir"></a>
### rmdir

```
rmdir(path)  or  rmdir(path, recursive)
```

Removes one namespace directory. With no second argument, only an empty directory (errors, from the real filesystem, if it isn't). Pass true as a second argument to remove a non-empty directory and everything beneath it.

<a id="checkout"></a>
### checkout

```
checkout(path, closure)
```

Materializes a namespace subtree to a real scratch directory, runs closure with that real Path, writes back any changes when it returns. For tools (vim, a compiler) that need a real seekable path, not just bytes.

<a id="host-path"></a>
### host_path

```
host_path(path)
```

The real OS path behind a namespace Path, as a String — e.g. host_path(/work/a.go) is "/home/me/proj/a.go" when /work is bound to that directory. Works for dir() binds, /local, and path-binds of those; anything with no OS path (dial() remotes, /jobs, /env, synthetic directories, union binds) is an ErrorVal. Local namespace only.

<a id="source"></a>
### source

```
source(path)
```

Runs a kyu file from the namespace against the session, as if typed at the prompt — e.g. source(/ns/binds) replays this namespace's binds. A parse error is an ErrorVal and runs nothing; a runtime error aborts. Runs arbitrary kyu with your full authority, so cat() a peer's file before sourcing it.


## Inspecting the namespace

What is bound where, and how it got that way.

<a id="binds"></a>
### binds

```
binds()  or  binds(path)
```

Every layer bound in the namespace (or, with a path, at or beneath it) as a Table of Records (dst, src, disp, ro, dev), in bind order — the structured view of /ns/binds, whose text is replayable kyu. src is null for a bootstrap bind with no kyu spelling; disp is the canonical replay disposition (replace for a path's first layer, after for the rest), not the one originally given. dev is the id ls/stat stamp on that layer's files (0 for a layer that binds an existing path: its files keep their source's id).

<a id="bind-log"></a>
### bind_log

```
bind_log()
```

Every successful bind and unbind so far, oldest first, as a Table of Records (seq, time, op, dst, src, disp) — what was actually typed, including the before/after that binds() can't recover and every unbind. The text form, /ns/log, is replayable kyu. Capped at the newest 1000 entries.

<a id="which-bind"></a>
### which_bind

```
which_bind(path)
```

Which bind point and union layer serves a path, as a Record (path, kind, dst, src, layer, layers, dev, inner) — the layer behind one path (ls's dev field gives it per entry). kind is layer, bindpoint or tree; an unresolvable path is an ErrorVal. Local namespace only.


## Remote hosts

Reaching another 9sh and running things there.

<a id="dial"></a>
### dial

```
dial(addr)  or  dial(addr, fingerprint)
```

Connects to a remote 9sh/9P peer, or a local Unix-socket 9P server, and returns an unbound MountHandle — bind grafts it in: bind dial("host:2049"), /n/host. Mutual TLS + 9auth identity for host:port; same-UID trust only for a socket path. The first time you reach a host:port it's unknown: the plain REPL asks whether to trust its fingerprint, while the TUI refuses and shows the fingerprint instead. Check it on that host (9sh -fingerprint there) and pass it as the second argument; it's remembered in ~/.config/9/known-peers, so later dials need only the address. The server must also list your fingerprint (9sh -fingerprint here) in its ~/.config/9/authorized-peers.

<a id="at-host"></a>
### @host

```
@host { ... }  @/path { ... }  @(expr) { ... }
```

Re-roots job creation at a bound peer's own /jobs for the block — 'proxy jobs,' no separate remote-job protocol. A fullscreen program (fullscreen_programs) runs on the peer too, shown here on a pty: @srv { %htop }. The operand is a mount point, a Path like bind's destination: `@host` is shorthand for `@/n/host` (always a literal name, never a variable), `@/path` names any mount, and `@(expr)` takes any expression that yields a Path, so it can be computed: `@(/n + name) { %uptime }`, or over a list `hosts | each { |h| @(/n + h) { %uptime } }`.

<a id="hosts-run"></a>
### hosts_run

```
hosts_run(hosts, { ... })  or  hosts_run(hosts, { |host| ... }, false)
```

Runs the block on every host, as if inside @host { ... }, in parallel unless the third argument is false, and returns one row per host, in order: host, ok, exit_code (the block's last %cmd's, or null), output (the block's value as text) and error. A host is a bound name ("web1" is /n/web1), a mount Path (/mnt/ci), or an address dialed for this call only ("web1:2049", a socket path); an unreachable or unbound host is a row with ok false, not an error. Everything runs in a private copy of the namespace, so dialed hosts and any binds the block makes are gone afterwards. In parallel each host gets its own copy of your variables (assignments don't come back; use the result); with false the block runs in your scope. A block parameter receives the host. Fullscreen programs are refused. Pipeable: hosts | hosts_run({ %uptime }) | where { |r| !r.ok }.


## Running programs and jobs

External commands, background jobs, and terminals.

<a id="pct-cmd"></a>
### %cmd

```
%cmd arg1 arg2 ...  %/path/to/cmd ...  %(expr) arg1 arg2 ...
```

Calls an ordinary external/legacy binary, found on PATH or named by a path (%./app, %/opt/x/bin/x; a relative path resolves against cd()'s directory, and a namespace-only path is an error). Routes through /jobs when a namespace is attached, so it shows up in session history like any job. Its output is Bytes: shown as it arrives at the prompt or as a script's last statement, collected whole by x := %cmd, and in a pipe passed on while the command still runs (see |). Having enough of it stops the command, as in %yes | %head. A Path argument that only resolves in the namespace, not on the real filesystem, errors with a hint to use checkout instead of reaching the binary as a meaningless literal string. If the command's name is listed in the fullscreen_programs kyu variable (see /config/config.ky), it instead gets the real screen and keyboard directly — no job, no capture — with any namespace-only Path argument transparently checked out and written back instead of erroring; can't be backgrounded with plain & (&pty works). Inside @host { ... } a fullscreen program runs on that host instead, on a pty shown here. The command name can be computed too: %(expr) evaluates expr to a String or Path at call time first, then behaves exactly like a literal %name from there — the %-sigil counterpart to @(expr) for a job's mount point. A bareword native_programs call (no % sigil, e.g. 9ed) has no computed-name form.

<a id="native-programs"></a>
### native_programs

```
cmdname arg1 arg2 ...  (no % needed)
```

A third call form, for external programs that are themselves namespace-aware (e.g. 9ed, 9vcs) rather than legacy Bytes-only binaries: any name listed in the native_programs kyu variable (see /config/config.ky) can be called bareword, no % sigil, same argument shape %cmd takes. A Path argument is passed through as its literal path text, untouched — no checkout, no scratch copy — trusting the program to resolve it itself (dial 9sh's namespace socket, Walk an absolute path or one rooted at /local, fall back to a real OS path only if the namespace doesn't claim it). Extend it like fullscreen_programs: native_programs := native_programs + ["mytool"].

<a id="amp"></a>
### &

```
expr &
```

Backgrounds expr as a live job record: j.status, j.ctl = "kill", j | wait. A %cmd becomes a real subprocess job; any other expression (a bare { ... } block is auto-invoked with zero arguments) becomes an in-process one instead -- status.kind says which. j.stdout waits for the job to end and gives its recent output, up to job_output_limit; send it to a file to keep all of a lot (%sh "-c" "make > make.log" &). An in-process job's result comes back as bytes on its stdout field too, a pipe's items one per line, and a value too big for job_output_limit makes the job fail; killing one is cooperative (stops at its next loop iteration or function call, not instantly) since there's no real process to signal, and unbounded recursion is separately depth-bounded so a missing base case fails cleanly rather than crashing the session. In-process jobs are local only -- backgrounding non-%cmd code inside @host{ ... } is an error. A fullscreen %cmd (see %cmd) refuses plain & -- nothing to hand the real screen to if it isn't in the foreground; &pty works.

<a id="amp-pty"></a>
### &pty

```
%cmd args... &pty
```

Backgrounds a %cmd on a real pseudo-terminal instead of pipes, for interactive programs: j := %bash &pty, then attach(j) to use it and Enter ~. to leave it running. stdout and stderr merge into one stream (a terminal has no separate stderr); j.stdin = "ls\n" types into it; write(j.ctl, "resize 40 120") sets its size. Works inside @host { ... }, which is how a remote session you can detach from and come back to is made. Output kept is capped by job_output_limit, like any job's. Subprocess jobs only.

<a id="wait"></a>
### wait

```
job | wait
```

Blocks until a backgrounded job (from &, subprocess or in-process) reaches a terminal state, then returns it.

<a id="ps"></a>
### ps

```
ps()  or  ps(/n/host/jobs)
```

Every job at /jobs as a Table of Records (id, kind, state, argv, pid, exit_code, signal, error, detached, cwd, started_at, finished_at) — the structured, no-checkout-needed view of /jobs' own status files. Give a host's job root to list the jobs @host { ... } started there: ps(/n/srv/jobs) | where { |j| j.state == "running" }.

<a id="attach"></a>
### attach

```
attach(job)  or  attach(/n/host/jobs/3)
```

Takes over the terminal and streams raw bytes directly to/from a &pty job's own pty — Ctrl-D/Ctrl-C/Ctrl-Z reach it like a real terminal; Enter then ~. detaches (ssh's escape; ~~ sends a literal ~), leaving the job running to attach again later. Works on a remote @host{} job too. Give a job's directory instead of its record to pick a session up again after the record is gone (a restarted 9sh, another 9mux pane): find it with ls("/n/host/jobs/*") or cat(/n/host/jobs/3/status). Inside the interactive TUI, takes over the whole screen with a real terminal-emulator widget instead of raw-mode passthrough. Errors if job has no pty.

<a id="exit-code"></a>
### exit_code

```
exit_code()
```

The last foreground %cmd's real exit status — bash's $?, spelled as a function since kyu has no $-prefixed syntax.

<a id="cd"></a>
### cd

```
cd(path)
```

Sets the working directory %cmd subprocesses run in — per-session state, not a real chdir, since every entry point into a session shares one process.

<a id="pwd"></a>
### pwd

```
pwd()
```

Reads cd's working directory back in-process, falling back to the real os.Getwd() before cd() has ever been called.

<a id="host"></a>
### host

```
host()
```

This machine's real hostname — e.g. for an if host() == "laptop" { ... } conditional inside common.ky/hosts/&lt;hostname>.ky.

<a id="exit"></a>
### exit

```
exit()  or  exit(status)  or  exit("reason")
```

Stops what's running. At the prompt it quits 9sh, the same as Ctrl+D; in a script (9sh script.kyu) it ends the script; in a file run by source() or a startup file it ends just that file and the caller carries on; in a background & job it ends the job. Nothing after it runs. The argument only matters to a script, where it sets the exit status: none means 0; an int sets it directly (0 to 255); a string follows Plan 9's exits() — "" is success, anything else is the failure's reason, printed to stderr with status 1 (a Unix status can't hold a string). exit_code() reads a %cmd's status back.

<a id="quit"></a>
### quit

```
quit()
```

The same as exit(), under the other name people reach for.


## Variables and environment

kyu variables and the /env files.

<a id="vars"></a>
### vars

```
vars()
```

Lists your own := -defined kyu variables — name, kind, value — as a Table, filtered clear of builtins.

<a id="unset"></a>
### unset

```
unset(name)
```

Removes a kyu variable binding by String name. Reports whether one existed; refuses to remove a builtin.

<a id="getenv"></a>
### getenv

```
getenv(name)
```

Reads a real file under /env — Plan 9's own convention: environment variables are namespace files, not hidden shell state. A set variable is its value ("" when set to empty); an unset one is null, so getenv("EDITOR") ?? "vi" defaults only when it's unset, and if getenv("X") { ... } asks whether X is set. If /env can't be read, it's an error value rather than a silent "".

<a id="setenv"></a>
### setenv

```
setenv(name, value)
```

Writes /env/&lt;name>. setenv("PATH", ...) genuinely changes which binary %cmd resolves.

<a id="unsetenv"></a>
### unsetenv

```
unsetenv(name)
```

Removes /env/&lt;name>. A no-op on an already-absent name, not an error.


## Data pipelines

Working with Lists, Tables and Records through |.

<a id="where"></a>
### where

```
... | where { |row| cond }  or  ... | where { cond using _ }
```

Filters a Table/List by a boolean expression evaluated per row (see { ... } for _). where/select/etc. are plain functions, not keywords — the '{ |row| ... }' form is pipe-position sugar for a single-argument call; a named closure needs explicit parens, e.g. where(pred).

<a id="select"></a>
### select

```
... | select("field1", "field2", ...)
```

Projects a Table down to just the named fields (String field-name arguments, not barewords).

<a id="get-field"></a>
### get_field

```
record | get_field("name")  or  get_field("name", record)
```

The dynamic counterpart to record.field: reads one field by a runtime String name instead of a literal identifier. Same semantics as record.field otherwise (a missing field is a hard error, a live-backed field is read fresh). Composes with each for a list of property names: ["a", "b"] | each { |p| get_field(p, record) }.

<a id="sort-by"></a>
### sort_by

```
... | sort_by("field")
```

Sorts a Table/List by a field name (String), or by a { |row| expr } closure.

<a id="group-by"></a>
### group_by

```
... | group_by("field")
```

Groups a Table by a field name (String), or by a { |row| expr } closure, into a Table of {key, items} records.

<a id="each"></a>
### each

```
... | each { |row| expr }
```

Maps closure over every element, returning a new List/Table.

<a id="take"></a>
### take

```
... | take(n)
```

The first n elements. Stops whatever produces them once it has them, so %yes | take(3) ends.

<a id="first"></a>
### first

```
... | first
```

The first element, or null if empty. Stops whatever produces the rest.

<a id="last"></a>
### last

```
... | last  or  ... | last(n)
```

With no argument, the last element (or null if empty); with a count, a List of the last n elements.

<a id="count"></a>
### count

```
... | count
```

The number of elements.

<a id="skip"></a>
### skip

```
... | skip(n)
```

Every element after the first n.

<a id="reverse"></a>
### reverse

```
... | reverse
```

Elements in reverse order.

<a id="uniq"></a>
### uniq

```
... | uniq
```

Duplicate elements removed, order preserved.

<a id="flatten"></a>
### flatten

```
... | flatten
```

One level of nested Lists flattened into their parent.

<a id="sum"></a>
### sum

```
... | sum
```

The sum of a numeric List/field.

<a id="min"></a>
### min

```
... | min
```

The smallest element.

<a id="max"></a>
### max

```
... | max
```

The largest element.

<a id="avg"></a>
### avg

```
... | avg
```

The mean of a numeric List/field.

<a id="any"></a>
### any

```
... | any { |row| cond }
```

True if any element matches cond. Stops at the first that does.

<a id="all"></a>
### all

```
... | all { |row| cond }
```

True if every element matches cond. Stops at the first that doesn't.

<a id="range"></a>
### range

```
range(stop)  or  range(start, stop [, step])
```

A List of Ints, half-open like slicing: range(3) is [0, 1, 2]. A negative step counts down; a zero step or more than a million elements is an error. At the start of a pipe the numbers are made as they're needed, with no limit on how many: range(1, 1000000000) | where { _ % 7 == 0 } | first.

<a id="lines"></a>
### lines

```
text | lines
```

The lines of a text (a String, or a command's Bytes) as Strings without their newlines. Every list function does this by itself when it's given text, so it's only needed to make a List of lines: files := %ls | lines.

<a id="zip"></a>
### zip

```
xs | zip(ys)
```

A List of two-element Lists pairing elements by position, stopping at the shorter list.

<a id="keys"></a>
### keys

```
record | keys
```

A record's field names, in order, as a List of Strings. Never reads a field's value, so it is safe on a live job record.

<a id="values"></a>
### values

```
record | values
```

A record's field values, in key order. A live-backed field is read fresh (a job's wait blocks; its ctl fails) — pick fields with keys and get_field instead.

<a id="to-json"></a>
### to_json

```
... | to_json
```

Renders a value as a JSON String.

<a id="from-json"></a>
### from_json

```
from_json(str)
```

Parses a JSON String into kyu values.


## Printing, strings and conversion

Printing lines, and text, patterns, numbers and times.

<a id="echo"></a>
### echo

```
echo(args...)  or  ... | echo
```

Prints its arguments as one line, separated by spaces: echo("total:", n). Strings are printed without quotes, a %cmd's output as its text, anything else as the prompt shows it; echo() prints an empty line. Like every kyu function it needs parentheses: echo "hi", the way a shell spells it, is a parse error that shows the right form. It prints as it runs, so it works in scripts, loops and each blocks, and returns null. In a background job it writes to the job's stdout; in hosts_run, to that host's output column.

<a id="format"></a>
### format

```
format(tmpl, ...args)
```

Positional "{}" interpolation — the placeholder count must exactly match the argument count.

<a id="to-str"></a>
### to_str

```
to_str(value)  or  ... | to_str
```

Any value as a String: the same text format("{}", value) gives, except a command's output. A String passes through unchanged (no quotes added). Bytes — what a %cmd returns, or a job's stdout — become their text, so output can go on into string builtins: %hostname | to_str | trim, or %ls | to_str | trim | split("\n"). (format("{}") shows Bytes as a "&lt;N bytes>" summary.)

<a id="to-int"></a>
### to_int

```
to_int(str_or_number)
```

Parses a String into an Int (base 10); truncates a Float; an Int passes through unchanged. An unparseable String is an ErrorVal, not a hard error — a script's own args are always String, so this is how you do arithmetic on one.

<a id="to-float"></a>
### to_float

```
to_float(str_or_number)
```

Parses a String into a Float; an Int/Float pass through (widening/unchanged). An unparseable String is an ErrorVal, same as to_int.

<a id="round"></a>
### round

```
round(places, number)
```

Rounds to places decimal digits, half-away-from-zero; always returns a Float. For turning a number into a String with that precision, pipe into format: number | round(2) | format("{}").

<a id="split"></a>
### split

```
split(sep, str)
```

Splits a String on sep into a List of String.

<a id="trim"></a>
### trim

```
trim(str)
```

Leading/trailing whitespace removed.

<a id="replace"></a>
### replace

```
replace(old, new, str)
```

All occurrences of old replaced with new.

<a id="contains"></a>
### contains

```
contains(sub, str)  or  contains(elem, list)
```

True if str contains substring sub, or if list has an element equal to elem.

<a id="join"></a>
### join

```
list | join(sep)
```

Joins a List's elements into one String with sep between them. (Not join_path — that builds a Path from a base plus segments.)

<a id="len"></a>
### len

```
len(str_or_list)
```

Rune count for a String, element count for a List/Table — count's sibling for strings.

<a id="repeat"></a>
### repeat

```
repeat(n, str)
```

str tiled n times, e.g. repeat(5, "-") for a separator line.

<a id="pad-left"></a>
### pad_left

```
pad_left(width, str)  or  pad_left(width, fill, str)
```

Right-aligns str within width, padding on the left (space by default, or fill if given). No-op if str is already >= width.

<a id="pad-right"></a>
### pad_right

```
pad_right(width, str)  or  pad_right(width, fill, str)
```

Left-aligns str within width, padding on the right. No-op if str is already >= width.

<a id="upper"></a>
### upper

```
upper(str)
```

Uppercased.

<a id="lower"></a>
### lower

```
lower(str)
```

Lowercased.

<a id="starts-with"></a>
### starts_with

```
starts_with(prefix, str)
```

True if str starts with prefix — an anchored check, unlike contains.

<a id="ends-with"></a>
### ends_with

```
ends_with(suffix, str)
```

True if str ends with suffix.

<a id="index-of"></a>
### index_of

```
index_of(needle, str_or_list)
```

The first position of needle: a rune index for a String, an element index for a List/Table (needle compared by value equality). -1 if not found.

<a id="match"></a>
### match

```
s | match(pattern)
```

Whether the regular expression matches anywhere in s (anchor with ^ and $ for the whole string). Go RE2 syntax: linear time, no backreferences or lookaround. A bad pattern is an error.

<a id="capture"></a>
### capture

```
s | capture(pattern)
```

The first regex match as a List of Strings — the whole match, then each group — or null if nothing matches. A group that didn't take part is null in its slot.

<a id="replace-re"></a>
### replace_re

```
s | replace_re(pattern, repl)
```

Replaces every regex match, expanding $1 / ${name} in repl to that group. replace() is the literal, no-regex form.

<a id="format-time"></a>
### format_time

```
format_time(layout, epoch_seconds)
```

Renders stat/ls's raw mtime/atime (Unix epoch seconds) as a String using layout, Go's reference-time format ("2006-01-02 15:04:05").

<a id="humanize-time"></a>
### humanize_time

```
humanize_time(epoch_seconds)
```

Renders stat/ls's raw mtime/atime as a short relative phrase ("5 minutes ago", "in 3 hours") against the current time.


## The language

Operators, blocks, control flow and errors.

<a id="operators"></a>
### operators

```
a + b  a == b  a && b  !a  a ?? b  x?  ...
```

Arithmetic: + - * / % (/ between Ints is whole-number division). + also joins Strings, Lists and Paths (/n + "x" is /n/x). Comparison: == != &lt; > &lt;= >=. Logic: && || ! — they short-circuit and always give true or false; only false, null and an error value count as false (0, "" and [] are true). a ?? b is a, unless a is null or an error value, then b (evaluated only then): to_int(s) ?? 0, capture(line, re) ?? [], xs | first ?? "none". A hard error in a (an undefined name, a missing field) isn't caught. x? returns early from the enclosing block or function with x when x is an error, and is x otherwise. | pipes a value into a function as its last argument. Precedence, loosest first: ??, |, ||, &&, == !=, &lt; > &lt;= >=, + -, * / %, then ! and postfix . () ?.

<a id="closures"></a>
### { ... }

```
{ |a, b = 1| body }  or  { body using _ }
```

A closure: a function written inline, most often handed to where, each, sort_by or select. |params| names its parameters (a default makes one optional; defaults must come last). A block with no |params| that is called with one argument gets it as _, so where { _.size > 0 } is where { |f| f.size > 0 }. In a nested block, _ is the innermost block's own; name a parameter to reach an outer one: where { |r| r.items | any { _ > r.min } }. Its value is its last expression. Called with no arguments, it sees the variables around it, including any _.

<a id="if"></a>
### if

```
if cond { ... } [else { ... }]
```

A block's last expression is its value — what prints at the REPL.

<a id="while"></a>
### while

```
while cond { ... }
```

kyu's only loop construct, with break/continue. A self-referencing closure also works for recursion.

<a id="error"></a>
### error

```
error(msg)
```

Builds an ErrorVal directly — falsy, flows through a pipeline as an ordinary value; a trailing ? promotes it to a hard abort.

<a id="help"></a>
### help

```
help()  or  help(name)
```

The language reference, from inside 9sh: help("bind") is one entry as a Record (name, signature, description, category); help() is every entry as a Table, so help() | where { |d| d.name | contains("time") } searches it. The TUI's ? screen shows the same entries. An unknown name is an ErrorVal.


## Settings

Variables 9sh reads. Defaults live in ~/.config/9/config/config.ky; change them there, in a dotfile, or at the prompt.

<a id="fullscreen-programs"></a>
### fullscreen_programs

```
fullscreen_programs := ["vim", "htop", ...]
```

Commands that get the real screen and keyboard instead of a captured job: %vim, %htop, %less, %ssh and the rest of the default list in config.ky. A namespace-only Path argument is checked out to a real file and written back when the program exits. Inside @host { ... } the program runs on that host, on a pty, shown here. Matched by the command's last path element. Extend it from common.ky: fullscreen_programs := fullscreen_programs + ["btop"].

<a id="history-mode"></a>
### history_mode

```
history_mode := "all" | "unique"
```

Controls how a submitted line is added to REPL recall history. "all" (the default) keeps every submission, duplicates included. "unique" removes any earlier occurrence of an identical line before appending it, so history never holds two copies of the same command and Ctrl-R search stays decluttered.

<a id="job-output-limit"></a>
### job_output_limit

```
job_output_limit := 1048576
```

How many bytes of its recent output /jobs keeps for each job (default 1 MiB; 0 = no limit). Older output is dropped, so a long-running job or terminal session (htop, a shell, on this host or as the server for a peer's @host jobs) doesn't grow without end. It never shortens what a command gives to a pipe or a variable: x := %cmd is always whole. j.stdout gives the kept part, and j.status.output_start is above 0 when that isn't all of it; attach() starts from the oldest kept byte, and the program redraws. Takes effect at the next prompt, for running jobs too.

<a id="finished-jobs-limit"></a>
### finished_jobs_limit

```
finished_jobs_limit := 100
```

How many finished jobs stay in /jobs and ps() (default 100; 0 = no limit). Older ones leave the listing, and their memory goes once nothing holds them open; a job record you still hold keeps working. Jobs finished in the last minute are always kept. Their session history lines stay.

<a id="transcript-limit"></a>
### transcript_limit

```
transcript_limit := 10000
```

How many lines the TUI's transcript keeps (default 10000; 0 = no limit). Older lines are dropped, like a terminal's scrollback; values in variables aren't touched. Whatever the number, the transcript holds at most 2 MiB of text, unless the limit is 0. Takes effect at the next prompt. TUI-only.

<a id="source-config"></a>
### source_config

```
source_config()
```

Re-runs config.ky, then common.ky/hosts/&lt;hostname>.ky, against this session — the same startup sequence cmd/9sh runs once at launch, callable again at runtime. Additive: a plain bind refreshes its destination (default disposition is replace), a := redefinition overwrites, and only an explicit before/after union bind actually stacks another layer.

<a id="reset-config"></a>
### reset_config

```
reset_config()
```

source_config's fresh-start sibling: first clears every := -defined variable and unbinds every namespace entry outside jobs/local/env/config/session/ns, then does exactly what source_config does — so a removed bind or variable actually goes away instead of lingering from a previous source. Limitation: those six roots are never touched, so a layer a dotfile bound onto one of them (before/after, or a replacing bind) survives a reset — bind such layers at a path outside the six to keep them resettable, or restart 9sh.


## Interactive TUI

Only in the TUI (run 9sh with no arguments in a terminal).

<a id="history"></a>
### history

```
history()
```

The current session's REPL recall history (Up/Down, Ctrl-R) as a Table (index, text) — index is what history_delete(index) takes. TUI-only: the plain -repl/script entry points have no recall history to list.

<a id="history-delete"></a>
### history_delete

```
history_delete(index)
```

Removes one history() entry by index. Reports whether one existed there (unset()'s own convention), not an ErrorVal.

<a id="history-clear"></a>
### history_clear

```
history_clear()
```

Removes every history entry. Ctrl+L's transcript-clear deliberately leaves history untouched — this is the explicit way to clear it too.

<a id="wrap"></a>
### wrap

```
wrap()  or  wrap(on)
```

Reports (no argument) or sets (true/false) whether the REPL wraps long lines onto the next row — the same setting Alt+Z toggles, for when a terminal or desktop shortcut keeps Alt+Z from reaching 9sh. Display only: results and copied text are never changed. TUI-only.

## Keys in the interactive TUI

Press `?` at an empty prompt to see these in 9sh.

```
Enter                  submit, or continue if brackets are still open
Tab                    complete the identifier before the cursor
                       (variables, builtins, keywords) -- right after
                       a % sigil, an external command from PATH;
                       inside a bare Path, real filesystem and
                       namespace entries merged -- fills the longest
                       common match, cycles candidates on repeated Tab
Ctrl+R                  reverse history search -- type to search;
                         Up (or Ctrl+R again) for an older match,
                         Down for a newer one; Enter runs the match,
                         Esc loads it without running it
Left/Right              move the cursor; Ctrl+Left/Right by word
Home/End (Ctrl+A/E)     jump to the start/end of the current line
Backspace/Delete        delete before/after the cursor
Ctrl+W                  delete the word before the cursor
Ctrl+U / Ctrl+K          delete to line start / delete to line end
Ctrl+L                   clear the transcript (history is untouched --
                         history_clear() clears that separately)
Up/Down                  move between the lines of a multi-line input;
                         from its first/last line, recall the
                         previous/next submitted input
PgUp/PgDown, mouse wheel  scroll the transcript
Ctrl+C                   copy the whole transcript -- or, while a
                         foreground %cmd or kyu evaluation is still
                         running, interrupt it instead
Alt+C                    copy only what's currently visible
Alt+Z                    toggle wrapping long lines (on by default;
                         off cuts them at the edge -- display only,
                         copied text is never split); if Alt+Z
                         doesn't reach 9sh, use wrap(false)/wrap(true)
paste (Ctrl+Shift+V)     inserts at the cursor (not in this screen)
Enter, then ~.           while in attach(job): detach, leaving the job
                         running (~~ types a literal ~)
? (at an empty prompt)  toggle this help screen
Ctrl+D (at an empty prompt)  quit 9sh -- or type exit() / quit()

Running a fullscreen program (vim, top, ssh, ... -- see
fullscreen_programs in /config/config.ky) hands this whole screen
and keyboard to it directly until it exits; a namespace-only Path
argument is checked out and written back automatically, no
checkout() call needed. Mouse wheel and PgUp/PgDown scroll its
scrollback too (up to 10,000 lines), unless the program manages
its own full-screen display (vim, htop, less, ...), in which case
those keys go to it as normal.

For a real multi-pane terminal (a shell and a kyu session side by
side, say) see github.com/sandgorgon/9mux -- this screen is always
exactly one kyu session, by design (see this package's own doc
comment).
```
