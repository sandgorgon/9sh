# 9sh

[![CI](https://github.com/sandgorgon/9sh/actions/workflows/ci.yml/badge.svg?branch=master)](https://github.com/sandgorgon/9sh/actions/workflows/ci.yml?query=branch%3Amaster)

A Plan-9-flavored Linux login shell: per-process namespaces, structured
pipes, and a small scripting language called **kyu**, built on top of
[`9p`](https://github.com/sandgorgon/9p), [`9vcs`](https://github.com/sandgorgon/9vcs),
[`9auth`](https://github.com/sandgorgon/9auth), and
[`tui`](https://github.com/sandgorgon/tui). It's meant to be the actual
shell you work in day to day.

The goal is genuine innovation, not another bash/zsh/fish remix: lean
into Plan 9's ideas — everything is reachable through one composable
namespace, that namespace is per-process and built purely by `bind` (no
FUSE, no OS mount table), and network transparency comes from 9P itself
rather than a bolted-on remoting layer.

**New to 9sh?** Read the [guide](docs/guide.md): it goes from the first
launch to running programs on other machines from your own terminal.
The [reference](docs/reference.md) lists every builtin, setting and key,
and [`examples/`](examples/) has small scripts to run. Changes are in the
[CHANGELOG](CHANGELOG.md); to work on 9sh itself, read
[CONTRIBUTING.md](CONTRIBUTING.md).

## Requirements

- Go 1.26 or later.
- Optionally, [`9vcs`](https://github.com/sandgorgon/9vcs) on `PATH` for
  session history — 9sh runs fine without it, just without that one
  feature.

## Install

Grab a prebuilt binary from the
[Releases page](https://github.com/sandgorgon/9sh/releases) — each
release has `.tar.gz`s for `linux/amd64`, `linux/arm64`,
`darwin/arm64`, and `darwin/amd64`, plus a `.sha256` to verify against:

```
curl -LO https://github.com/sandgorgon/9sh/releases/download/<tag>/9sh_<tag>_linux_amd64.tar.gz
tar xzf 9sh_<tag>_linux_amd64.tar.gz
```

That unpacks a directory with the `9sh` binary, `LICENSE`, this
`README.md`, the `docs/` guide and reference, and the `examples/`. Put the binary somewhere on your `PATH`.

Or build from source:

```
go build -o 9sh ./cmd/9sh
```

Run it with no arguments in a real terminal to get 9sh's own single-
screen interactive TUI (the default, primary way to use it — live
syntax highlighting, Ctrl-R history search, Tab completion); pipe
something into stdin or pass `-repl` for a plain line-based REPL; pass
a script path to run headlessly. For a real multi-pane terminal (9sh
alongside a shell, or several 9sh sessions side by side), see
[`9mux`](https://github.com/sandgorgon/9mux) — a separate project, not
something this binary hosts itself (see "Design" below for why).

## Quick start

```
9sh> bind /local, /work
9sh> ls("/work/*.go")
9sh> j := %sleep "5" &
9sh> j.status.state
"running"
9sh> j | wait
```

To learn 9sh step by step, read the [guide](docs/guide.md). To look
something up, [docs/reference.md](docs/reference.md) has every builtin,
keyword, setting and TUI key (generated from the same text `help(name)`
and the `?` screen show, so it's always current). To learn by running
real programs, see [`examples/`](examples/) — twelve small, verified
`.ky` scripts, one feature area each (namespace basics, jobs, data
pipelines, strings, control flow, env/kyu vars, remote namespaces, file
ops, namespace introspection and safety, regex and collections, pty jobs
and `attach()`, host paths).

### Command-line flags

| Flag | Does |
|---|---|
| *(none)* | The interactive TUI in a terminal; a plain REPL when stdin isn't one |
| `SCRIPT [ARGS...]` | Run a kyu script; `ARGS` are its `args` |
| `-c PROGRAM [ARGS...]` | Run the kyu program given on the command line, like a script file; `ARGS` are its `args` |
| `-repl` | The plain line-based REPL, even in a terminal |
| `-listen HOST:PORT` | Serve this namespace to authorized peers over mutual TLS (see [Remote hosts](#remote-hosts)) |
| `-listen-root PATH` | With `-listen`: serve only `PATH`, as the peer's `/` |
| `-listen-ro` | With `-listen`: peers can read but never change anything |
| `-listen-unix PATH` | Serve this namespace on a Unix socket, to your own user only |
| `-serve` | No prompt: start up as usual, then only serve on `-listen`/`-listen-unix`, logging to stderr, until SIGINT/SIGTERM |
| `-fingerprint` | Print this install's identity fingerprint, for a host's `authorized-peers` |
| `-version` | Print the version |

`-c` makes one-off namespace work easy from another shell or a cron
job, using the same config, dotfiles and binds as the prompt:

```
9sh -c 'cp(/local/report.pdf, /n/ram/report.pdf)?'
```

As in a script file, a builtin that fails returns an error value and
the program carries on. If the program's final value is an error, it is
printed to stderr and the exit status is 1; an error from an earlier
statement doesn't change the status. End a call with `?` to stop there
with exit status 1.

What follows covers each feature in depth, organized by area so you
can jump to what you need instead of reading it as one wall of text:
[Namespace and binding](#namespace-and-binding),
[Jobs and processes](#jobs-and-processes),
[Pty jobs and remote terminals](#pty-jobs-and-remote-terminals),
[Language basics](#language-basics),
[Data, pipelines, and collections](#data-pipelines-and-collections),
[Environment, cwd, and scripts](#environment-cwd-and-scripts),
[Remote hosts](#remote-hosts).

## Namespace and binding

- `bind SRC, DST[, before|after|replace][, ro]` grafts something onto the
  namespace — a local directory, a job-control tree, a dialed remote
  peer's whole namespace, all the same mechanism. The trailing words
  can come in either order, each at most once. `ro` makes the bind
  read-only: opening for write, creating, removing, renaming and
  writing all fail through it (`ls`/`stat` also drop the write bits),
  so `bind /n/peer, /peer-view, ro` is a safe window onto a peer. It's
  a property of *that bind*, not of the tree: the same directory bound
  elsewhere without `ro`, or reached by its original path, stays
  writable, and an `ro` view reflects changes made that way. With
  `before`/`after` in a union, a create goes to the first layer, so a
  read-only first layer refuses creates even if a later layer would
  accept them. `binds()`, `bind_log()` and `which_bind()` report it as a
  `ro` field, and `/ns/binds` and `/ns/log` spell it back out so a
  replay keeps it.
- `in_ns { ... }` runs a block against a private copy of the namespace
  (Plan 9's `rfork`): binds and unbinds inside don't leak out,
  everything already bound is visible inside, and the original comes
  back however the block ends — normally, on an error, or through a
  `break`. Try a risky rebind with no cleanup to write:
  `in_ns { bind dir("/tmp/scratch"), /work; %make }`. What's copied is
  the bind *tree*, not content: a bind is a view, so a write through a
  shared directory still reaches the real directory, and `/ns/binds`
  and `/ns/log` inside the block describe the block's namespace (the
  log starts from the outer history). A `bind /a, /b` made earlier
  follows the copy's `/a`, not the original's. A `%cmd ... &` job
  started inside keeps running after the block and shows up in `ps()`;
  a network `-listen` peer keeps seeing the original namespace, never
  the block's. Variables defined inside are block-scoped, like `if`, and
  the block's value is its last value.
- `unbind DST` clears whatever's bound at `DST` — the inverse of
  `bind`, same statement-not-function shape (a namespace-mutating verb
  stays a keyword). Unbinding something never bound is an error.
- `glob(pattern)` — e.g. `glob("/local/*.go")` — matches namespace
  entries, not real OS paths (most of the namespace, like `/jobs` or a
  remote `/n/host` mount, has no OS path at all). Returns a `List` of
  `Path`, pipeable like anything else: `glob("/local/*.go") | count`.
  Single directory only, no recursive `**`, and always an explicit
  path — kyu has no notion of a "current namespace directory" (`cd`'s
  cwd is a separate, OS-path-only concept, just for subprocesses).
- `stat(path)`/`ls(pattern)` are `glob`'s metadata-bearing siblings:
  `stat` returns one `Path`'s real properties as a `Record` (`path`,
  `name`, `size`, `is_dir`, `mode` as an `"rwxr-xr-x"` string, `mtime`/
  `atime` as Unix-epoch `Int`, `uid`, `gid`, `dev`); `ls(pattern)` is `glob`'s
  own directory-and-pattern matching, but returns a `Table` (`List` of
  those `Record`s) instead of bare `Path`s — the real `ls -la`
  experience, native to the namespace. `glob` itself is left alone for
  when you just want plain `Path`s to pipe into `bind`/`checkout`/etc.
  `stat`/`ls`'s `mtime`/`atime` are raw Unix-epoch `Int`s — pipe them
  into `format_time(layout, epoch_seconds)` for a fixed rendering (Go's
  reference-time layout string) or `humanize_time(epoch_seconds)` for a
  short relative one (`"5 minutes ago"`, `"in 3 hours"`).
- `find(dir, pattern)` is `glob`'s recursive sibling: walks every
  subdirectory beneath `dir`, matching `pattern` against each entry's
  base name at every depth (both files and directories are eligible,
  and a matching directory is still recursed into). Returns a `List` of
  `Path`, same as `glob`. A separate two-argument builtin rather than a
  `**` convention bolted onto `glob`'s own pattern string.
- `cat(path)` reads one namespace file's whole content back as a
  `String`, pipeable straight into `split`/`trim`/`contains`/etc — no
  `checkout()` round trip needed just to see what's in a namespace-only
  file (an `/env` var, a job's `status`/`ctl` file). `cp(src, dst)`
  copies one `Path`'s content to another, both ordinary namespace
  paths — a real OS file, a remote `/n/host` mount, or anything else
  bound in can be either side, with no separate transfer protocol,
  since they're already the same namespace once bound. For a regular
  file, `dst` may be an existing file (overwritten) or a new one at an
  already-existing directory level — and an existing *directory* `dst`
  means "into it", as with Unix `cp`: `cp(/f, /d)` writes `/d/f`. A
  directory `src` is copied as a full recursive tree to a fresh
  destination (`cp(/a, /d)` with `/d` a directory copies to `/d/a`); a
  destination that already exists under that name is refused, since
  there are no merge semantics yet, and a directory can't be copied into
  itself.
  `rm(path)` removes one namespace file, anywhere `cp`'s `dst` can
  reach — use `rmdir` for a directory. `mv(src, dst)` moves/renames — a
  real in-place rename (no content copied) when `src`/`dst` share a
  parent directory (works on a directory `src` too, since it's a
  metadata-only rename), otherwise a copy-then-remove (a recursive tree
  copy for a directory `src`). An existing directory `dst` means "into
  it" here too (`mv(/a/f, /d)` moves it to `/d/f`), with the same
  fresh-name restriction as `cp`'s directory mode; moving a file onto
  itself (`mv(/d/f, /d)`) or a directory into itself is refused rather
  than deleting anything. `mkdir(path)` creates `path`,
  creating any missing intermediate directories along the way (`mkdir
  -p` semantics) — a no-op if `path` already exists as a directory.
  `rmdir(path)` removes one empty namespace directory (errors, from the
  real filesystem, if it isn't); `rmdir(path, true)` removes it and
  everything beneath it.
- `write(path, str)` replaces a namespace file's content with a
  `String`, creating it (in an existing directory) if needed;
  `append(path, str)` adds to the end. `cat`'s write-side counterpart,
  through the same namespace as everything else — a real file, a remote
  `/n/host` path, `/env`, a job's `ctl` (`write(/jobs/3/ctl, "kill")`,
  the path form of `j.ctl = "kill"`). A failure is an `ErrorVal`.
- `binds()` returns every layer bound in the namespace as a `Table` of
  `Record`s (`dst`, `src`, `disp`, `ro`, `dev`), in bind order; `binds(path)` keeps
  only layers bound at `path` or beneath it, by whole path segments
  (`binds(/n)` is every remote mount, and doesn't match `/nfs`) — the structured view
  of `/ns/binds`, the way `ps()` is of `/jobs`. `cat("/ns/binds")` is
  the same list as replayable kyu (a bind with no kyu spelling, like
  the `/jobs` bootstrap, is a `#` comment), so it can be read, diffed,
  or `source`d; `/ns/binds.json` is the JSON for tools. `src` is the
  expression that produced the layer (`/local`, `dial("h:2049")`,
  `dir("/u/x")`), null for bootstrap binds. `disp` is the canonical
  replay disposition — `replace` for a path's first layer, `after` for
  the rest — not the one originally passed to `bind`, which isn't
  recoverable once a later bind has spliced around it. Reads go
  through the namespace, so a peer's `/n/host/ns/binds` shows its binds
  too.
- `bind_log()` returns every successful `bind` and `unbind` so far,
  oldest first, as a `Table` of `Record`s (`seq`, `time`, `op`, `dst`,
  `src`, `disp`) — what was actually typed, which is the one thing
  `binds()` can't give you: the original `before`/`after`, and every
  `unbind` (a path you unbound simply vanishes from `binds()`).
  `cat(/ns/log)` is the same history as replayable kyu, one statement
  per entry with its time as a trailing comment, so `source(/ns/log)`
  re-runs it with each disposition intact; `/ns/log.json` is the JSON.
  Failed operations aren't logged (they changed nothing). The log keeps
  the newest 1000 entries, and says how many older ones it dropped.
  The in-memory log dies with the shell, so when session history is
  available every bind and unbind is also appended to
  `~/.config/9/session/binds/<day>.nrl` (one JSON object per line: `ts`,
  `host`, `pid`, `seq`, `op`, `dst`, `src`, `disp`, `ro`) and
  checkpointed into 9vcs with the job history — reachable as
  `/session/binds/…` like any other file, so "what was my namespace last
  Tuesday" is
  `cat("/session/binds/2026-09-15.nrl") | trim | split("\n") | each { |l| l | from_json }`.
  It starts after the shell's own bootstrap binds (identical every run)
  and includes what the startup configs bind; an `in_ns` block's private
  binds are deliberately not recorded. It is kept apart from `history/`
  so job-history readers never meet a bind record.
- `which_bind(path)` says what serves a path: a `Record` with `kind`
  (`layer` — inside a bound filesystem; `bindpoint` — exactly a bind
  point, e.g. a union directory; `tree` — a purely synthetic directory
  like `/n` when only `/n/host` is bound), `dst` (the bind point),
  `src` (the serving layer's source expression), `layer` (0-based union
  position), `layers` (how many `dst` has), and `inner` (the path within
  the layer), and `dev` (see below). A union listing merges layers, so
  `ls` alone doesn't name the layer a name came from — `ls`'s `dev` field
  narrows it, and `which_bind` says exactly. It
  reports exactly what a real walk would do — first layer whose walk of
  the next name succeeds serves the rest, with no fallback to a later
  layer — and, unlike `binds()`, answers only for the local namespace.
  An unresolvable path is an `ErrorVal`.
- `host_path(path)` is the `Path` → `String` crossing for real files:
  the OS path behind a namespace path, e.g. `host_path(/work/a.go)` is
  `"/home/me/proj/a.go"` when `/work` is bound to that directory. It
  works for `dir(...)` binds, `/local`, and path-binds of those
  (`bind /local, /work` is followed back to its source, by the source
  path as it names things now); a bind point itself answers with its
  first layer's directory. Anything with no OS path — a `dial()` remote,
  `/jobs`, `/env`, a synthetic directory like `/n`, a union-expression
  bind — is an `ErrorVal`, never a guess. Local namespace only.
- `dev` is which server a file lives on, the way Plan 9's `Dir.dev` is
  (`ls -l` prints it there too): every file reached through a bound
  filesystem carries the id of the layer serving it, in `ls`/`stat` and
  in `which_bind` and `binds()` alike, so a name in a merged union
  listing can be matched to its layer with
  `binds() | where { |b| b.dev == e.dev }` — no per-entry `which_bind`
  needed. Two Plan 9 rules hold: `bind /src, /alias` doesn't change where
  a file lives, so `/alias`'s files keep `/src`'s id (and its own `binds()`
  row reports `dev` 0); and the ids are this namespace's own, so 9sh
  sends `dev` as zero to anything it serves (`-listen`, `-listen-unix`)
  and a peer that binds it stamps its own. Purely synthetic directories,
  like `/n` when only `/n/host` is bound, have `dev` 0. An id is never
  reused after `unbind`.
- `source(path)` runs a kyu file from the namespace against the session,
  exactly as if its text were typed at the prompt (defines and binds
  land in the session, not a local scope) — `source(/ns/binds)`
  replays this namespace's binds. A file that doesn't parse is an
  `ErrorVal` and runs nothing; a runtime error aborts, naming the path;
  a file that sources itself is cut off at 32 levels. It runs arbitrary
  kyu (`%cmd` included) with your full authority, so sourcing a peer's
  file (`source(/n/host/ns/binds)`) trusts that peer with your session —
  `cat()` it first, the way you'd read a downloaded shell script.
- `help(name)` — e.g. `help("bind")` — returns that builtin/keyword's
  signature and description as a `Record`; `help()` with no arguments
  returns every documented entry as a `Table`. The interactive TUI's
  help screen renders the exact same table as its language-reference
  section (press `2` there to jump straight to it), so the two can't
  drift apart.

## Jobs and processes

- `%cmd` calls out to an ordinary Linux binary; a `%cmd ... &` job is a
  live record — `j.status`, `j.ctl = "stop"`, `j | wait` all read/write
  through to real namespace files, not a snapshot.
- The command name can be a path instead of something on `PATH`:
  `%./build/app`, `%../tools/gen`, `%/opt/foo/bin/foo`. A relative one
  resolves against `cd()`'s working directory, like every other `%cmd`.
  It runs from the real filesystem only — a name that exists only in
  the namespace (`%/n/otherhost/bin/foo`) is a clear error, not a
  silent "no such file" — and it's matched against
  `fullscreen_programs`/`native_programs` by its last element, so
  `%/usr/bin/vim` still gets the real screen.
- The command name itself can be computed: `%(expr) arg1 arg2 ...`
  evaluates `expr` to a `String` (or `Path`) first, then behaves exactly like a
  literal `%name` from there — the `%`-sigil counterpart to `@(expr)`
  for a job's mount point (see [Remote hosts](#remote-hosts) below). A
  bareword `native_programs` call (no `%` sigil, e.g. `9ed`) has no
  computed-name form — the parser has to know a bareword names a live
  native program to route it there at all, which a name only known at
  runtime rules out.
- `&` isn't only for `%cmd` — any kyu expression can be backgrounded,
  as an in-process job instead of a subprocess one (`status.kind` says
  which, `ps()` lists both together). A bare `{ ... }` block is
  auto-invoked with zero arguments (`{ slow_thing() } &`, not just
  `f(x) &`, which was already a call); its result comes back the same
  way a `%cmd`'s output does — bytes on the job's own `stdout`
  field, once it reaches a terminal state (a pipe's items one per line).
  A value bigger than `job_output_limit` makes the job fail, rather than
  giving a part of it; write it to a file in the block. Local only: backgrounding
  kyu code inside `@host{ ... }` is a clear error, unlike `%cmd &`,
  which works there — running arbitrary kyu on a remote peer would mean
  shipping a live closure across the wire, a different, much bigger
  feature than this. Killing one is cooperative, not a real signal —
  there's no OS process to send one to, so a backgrounded `while true
  {}` or unbounded self-recursion only actually stops at its next loop
  iteration or function call after `j.ctl = "kill"`; both are also
  bounded on their own regardless (an in-process job's recursion can't
  exceed a fixed depth before erroring, so a bug like a missing base
  case fails cleanly instead of crashing the whole session).
- A job's `ctl` file takes one command per write: `start` (begin a
  pending job), `stop`/`resume` (`SIGSTOP`/`SIGCONT`), `kill`,
  `signal NAME` (`signal HUP`), `priority N` (the nice value of a running
  subprocess job), `pty` (opt a pending subprocess job into a real pty
  instead of plain pipes — see [Pty jobs and remote
  terminals](#pty-jobs-and-remote-terminals) below), `capture` (what a
  pipe uses, before `start`: the job's `capture` and `capture_err` files
  then give one reader all of the output, and the command waits when that
  reader is slow), `resize ROWS COLS`
  (only meaningful once opted into `pty`), and `detach` (sets the
  `detached` flag `status` and `ps()` report; the process itself is
  unaffected). `stop`/`resume`/`signal`/`priority`/`pty` are
  subprocess-only — an in-process job rejects them (there's no real
  process to pause, signal, renice, or attach a pty to), but
  `start`/`kill`/`detach` work on either kind. An unknown command is an
  error, never a silent no-op.
- `ps()` returns every job at `/jobs` as a `Table` of `Record`s (`id`,
  `kind`, `state`, `argv`, `pid`, `exit_code`, `signal`, `error`,
  `detached`, `cwd`, `started_at`, `finished_at`) — the structured,
  no-checkout-needed view of `/jobs`' own `status` files, e.g.
  `ps() | where { |j| j.state == "running" }`. `ps(/n/host/jobs)` lists
  a bound host's jobs instead, the ones `@host { ... }` started there.
- `%cmd1 && %cmd2` / `%cmd1 || %cmd2` chain by real exit status, like a
  shell — `&&`'s right side runs only if the left command exited 0;
  `||`'s only if it didn't. Only a *bare* `%cmd` operand gets this —
  `x := %cmd1; x && ...` sees `x` as an ordinary (always-truthy)
  `Bytes` value instead, since storing the result first is an explicit
  opt-out. The chain's own result is always a plain `Bool`, never
  whichever command's output — chaining is for control flow, not for
  seeing output; use `if exit_code() == 0 { %cmd2 }` when you want the
  latter, since a plain `if`'s block result is what actually gets
  printed at the REPL.
- `exit_code()` — bash's `$?`, spelled as a function since kyu has no
  `$`-prefixed syntax. Tracks only the last *foreground* `%cmd` — a
  backgrounded `%cmd &`'s exit code is already on its own job record
  (`j.status.exit_code`, `j | wait`).
- A `%cmd`'s output is shown as it arrives when nothing keeps it (at the
  prompt, or as a script's last statement), collected whole when
  something does (`x := %cmd`), and moves through a pipe while the
  command runs: see [pipes](#data-pipelines-and-collections).
- `|` is a structured pipe by default (`where`/`select`/`sort_by`/
  `group_by`/`each`/...), not raw bytes — `%` is the sigil that marks
  "this call is bytes, not structured data."
- A `%cmd` whose name is listed in `fullscreen_programs` (a kyu
  variable, defaulted in `/config/config.ky` — `vim`, `top`, `ssh`,
  `man`, ... out of the box) gets the real screen and keyboard
  directly instead of a job-tracked buffer, in every mode including the
  interactive TUI — it hands the whole screen to the program until it
  exits, then returns to the kyu prompt. A namespace-only `Path`
  argument is transparently checked out to a real scratch location and
  written back on exit, instead of erroring the way an ordinary `%cmd`
  would. No job, no captured value, and it can't be backgrounded with
  plain `&` (nothing to hand the real screen to if it isn't in the
  foreground; `&pty` works, see below) — edit `/config/config.ky` (or
  extend `fullscreen_programs` from `common.ky`) to add your own.
- Inside `@host { ... }`, a fullscreen program runs on that host, not
  here: `@srv { %htop }`, `@srv { %vim /etc/hosts }` or `@srv { %bash }`
  shows the remote program in your terminal (or TUI, or 9mux pane),
  over the same connection as everything else, with no ssh. It gets
  every key (Ctrl-] included) and control comes back when it exits;
  its exit code is `exit_code()`, as for a local one. Its arguments
  name the host's own files, so `%vim /etc/hosts` edits the host's
  file in place — unlike a local fullscreen program given a namespace
  path, nothing is copied here and written back. Under the hood it's a
  `&pty` job on the host, attached until it exits. For a session you
  can leave and come back to, start it yourself:
  `j := @srv { %htop &pty }`, then `attach(j)`.

## Pty jobs and remote terminals

- `%cmd args... &pty` is `&` plus the `pty` opt-in: `pty`, written
  directly after `&` with no separator required, requests a real
  pseudo-terminal for the backgrounded subprocess job instead of the
  default plain pipes — see the `ctl` vocabulary above (Jobs and
  processes) for what that changes. Subprocess-only: `&pty` on anything
  else (an in-process job) is a clear error at background time, the
  same reason `ctl pty` itself rejects an in-process job. A `&pty`
  job's `stdin` field is writable — `j.stdin = "some text\n"` reaches
  the real child exactly like typing at a real terminal — unlike a
  plain (non-pty) job, whose `stdin` is still pre-closed immediately
  once backgrounded (there's still no kyu syntax to feed one an ongoing
  byte stream): its `stdin` field exists but a write to it errors,
  since there's nothing left open to write to.
- `attach(job)` (see [`examples/11_pty_jobs_and_attach.ky`](examples/11_pty_jobs_and_attach.ky)
  for a worked example, including the exact line to try it with) takes
  over the terminal and streams raw bytes directly between it and a
  `&pty` job's real pty — the ssh-less terminal client: works the same
  whether `job` was created locally or via
  `@host{}` (the job record's own files are already correctly rooted
  at whichever host built it). Ctrl-D/Ctrl-C/Ctrl-Z reach the job
  exactly like a real terminal's line discipline would, and its window
  size follows the attaching terminal's own. Enter, then `~.`
  (ssh's escape: `~.` at the start of a line) detaches back to the kyu
  prompt without touching the job itself; `~~` sends a literal `~`. The
  job keeps running, exactly like a real detached session, and the same
  record can be attached again. `attach` also takes a job's directory,
  `attach(/n/host/jobs/3)`, which is how to get back into a session
  after the record that started it is gone (a restarted 9sh, another
  9mux pane). Errors clearly for a non-pty job. Outside the interactive
  TUI (plain `-repl` or a script), this puts the local terminal in raw
  mode and streams bytes directly, erroring if stdin isn't a real
  terminal. Inside the interactive TUI, it instead takes over the
  whole screen with a real terminal-emulator widget — the same
  screen-takeover a fullscreen `%cmd` (`vim`, `top`, ...) already uses,
  just driven by the job's pty instead of a locally-spawned process. A
  9mux pane running `9sh` gets this for free — 9mux already hosts any
  command generically, no 9mux-side changes were needed.
- A `pty` job (`ctl pty` while still pending, before `ctl start`) gets a
  real pseudo-terminal instead of plain pipes: `stdout`/`stderr` merge
  onto one stream (a real terminal has no separate stderr fd —
  `stderr`'s own growBuf stays empty), `stdin` writes reach the pty's
  line discipline directly (Ctrl-D sends EOF, Ctrl-C/Ctrl-Z become real
  signals, exactly like typing at a real terminal, instead of closing a
  pipe), `ctl signal`/`ctl resize` act on the job's whole process group
  (`resize ROWS COLS`, matching `stty size`'s own output order, changes
  what the child sees via `TIOCGWINSZ`; the kernel delivers `SIGWINCH`
  on its own), and `ctl kill` takes the whole process group with it, not
  just the one tracked pid. A plain (non-`pty`) job's `resize` is
  unchanged: recognized only to answer that there is no terminal to
  resize, since jobs run over pipes by default. `attach(job)` (above)
  is the client that attaches a real terminal emulator to a pty job's
  stdin/stdout, `&pty` the kyu syntax to request one — a
  `fullscreen_programs` entry is still how a *local* interactive
  program like `vim` gets the real screen, since there's no job/pty
  involved there at all.
- Memory stays bounded for long-running sessions, on whichever 9sh runs
  the jobs (yours, or the host's for `@host` jobs), by these settings in
  `config.ky` (or typed at the prompt; each takes effect at the next
  prompt, for running jobs too):
  - `job_output_limit := 1048576` (the default, 1 MiB): how much of its
    recent output `/jobs` keeps for each job. Older output is dropped, so
    a build, an `htop` or a shell left running for days doesn't grow
    without end; a job's `status.output_start` says where the kept output
    begins. What a command gives to a pipe or a variable is always whole
    (see [pipes](#data-pipelines-and-collections)): this is only about
    what stays to look at. On a `pty` job, `attach()` starts from the
    oldest kept byte and asks the program to redraw (SIGWINCH), since
    the kept part can start mid-screen.
  - `finished_jobs_limit := 100` (the default): how many finished jobs
    stay in `/jobs` and `ps()`. Older ones leave the listing, and their
    memory goes once nothing holds them open; a job record you still
    hold keeps working, and their history lines stay. Jobs that
    finished in the last minute are always kept, so whoever ran one can
    still read its output.

  - `transcript_limit := 10000` (the default): how many lines the TUI's
    transcript keeps, holding at most 2 MiB of text. Older lines go, as
    in any terminal's scrollback.

  `0` means no limit, for any of them.

## Language basics

- `echo("total:", n)` prints a line, its arguments separated by
  spaces. It prints as it runs, so scripts and loops can report
  progress. In a background job it writes to the
  job's stdout; in `hosts_run`, to each host's `output`.
- A block with no `|params|` that's handed one argument calls it `_`:
  `ls("/code/*") | where { _.size > 1000 }` is
  `where { |f| f.size > 1000 }`. `a ?? b` is `a`, or `b` when `a` is
  null or an error: `to_int(s) ?? 0`. `||`, `&&` and `!` short-circuit;
  only `false`, `null` and an error are false. The
  [reference](docs/reference.md#operators) has every operator.
- `while cond { ... }` loops, with `break`/`continue` — kyu's only loop
  construct; recursion via a self-referencing closure still works too.
- Closures take default parameters: `{ |a, b = 10| a + b }` — a later
  default may reference an earlier parameter (`{ |a, b = a| ... }`).
  Named, self-recursive, and mutually-recursive functions already work
  today via plain `name := { ... }` (a name is resolved when the
  closure is *called*, not frozen at creation), so there's no separate
  `func` keyword — default params were the one genuine capability gap.
- `format("hello {}, you're {}", name, age)` — positional `{}`
  interpolation, not new string-literal syntax; the placeholder count
  must exactly match the argument count. Pipeable like anything else:
  `name | format("hello {}")`.
- `vars()` lists your own `:=`-defined kyu variables — name, kind, and
  live value, as a `Table` (pipeable: `vars() | where { |v| v.kind == "path" }`).
  Unlike `/env`, kyu variables are plain lexical scope, not namespace
  state, so there's no `glob()`-able equivalent — `vars()` is the only
  way to see them, and it filters out builtins (they're `env.Define`d the
  same way, with no separate registry) so it only ever shows what you
  actually set. `unset(name)` is its companion, kyu variables' answer to
  `unsetenv`/`unbind`: removes a binding (reporting whether one existed,
  not erroring on a no-op — closer to `unsetenv`'s forgiving convention
  than `unbind`'s strict one) and refuses outright to remove a builtin.

## Data, pipelines, and collections

- **Pipes stream.** Items move through `a | b | c` one at a time, as they
  are produced, and every stage runs at once:
  `%tail "-f" "app.log" | where { _ | contains("ERROR") }` shows each line
  as it's logged, and `%yes | %head` ends. `where`/`each`/`select`/`take`/
  `skip`/`flatten`/`uniq`/`zip` pass items on; `sum`/`count`/`min`/`max`/
  `avg`/`last` keep only a running result; `take`/`first`/`any`/`all`
  stop the stages before them once they know enough, commands included
  (SIGPIPE, as in any shell); `sort_by`/`group_by`/`reverse`/`join` need
  everything first. Any other function, yours included, gets an ordinary
  value. Whatever keeps a pipe's result (`x := ...`) collects it, so there
  is no stream value to handle. `@web { %tail "-f" "log" } | where { ... }`
  streams from the host. At the prompt a pipe's items are shown one
  per line; a plain value such as `x` is shown whole.
- **Text becomes lines in a list function:** `%ls | where { _ |
  contains("go") }`, `cat(/local/log) | count`. Each line is a `String`,
  so numbers need `%seq "1" "4" | each(to_int) | sum`. `lines` does the
  same by name: `files := %ls | lines`.
- A command in a pipe that can't start makes the whole pipe that error
  value (`%nosuch | count ?? 0` is 0). An error part way through ends the
  pipe and stops its commands. A nonzero exit isn't an error, and
  `exit_code()` is the last command's.
- `cat`, `find` and `range` also produce as they go at the start of a
  pipe: `find(/code, "*.go") | first` stops looking after one.
- Regex and collection builtins: `s | match(re)` (bool, matches
  anywhere — anchor with `^`/`$`), `s | capture(re)` (the first match as
  a `List` — whole match then each group, a group that didn't
  participate is null — or null for no match), `s | replace_re(re,
  repl)` (`$1`/`${name}` expand in `repl`; `replace` stays the literal
  form). Patterns are Go RE2: linear-time, so a hostile pattern can't
  hang the shell, with no backreferences or lookaround; a bad pattern
  is an error. `range(stop)`/`range(start, stop[, step])` builds a
  half-open `List` of `Int`s, `xs | zip(ys)` pairs by position
  (stopping at the shorter), and `record | keys`/`record | values` list
  a record's fields — `keys` never reads a value so it's safe on a live
  job record, while `values` reads each field fresh like `record.field`
  (a job's `wait` blocks), so prefer `keys` plus `get_field` there.
- Data-pipeline builtins beyond `where`/`select`/`sort_by`/`group_by`/
  `each`: `last`/`skip`/`reverse`/`uniq`/`flatten`, `sum`/`min`/`max`/
  `avg`, `any`/`all`, `to_json`/`from_json`, and string ops `split`/
  `trim`/`replace`/`contains`/`join`/`len`/`repeat`/`pad_left`/
  `pad_right`/`upper`/`lower`/`starts_with`/`ends_with`/`index_of` — the
  `pad_*`/`repeat`/`len` group is for building an exact line of output
  (a fixed-width column, a separator rule) rather than free-text
  templating, which is what `format` is for. `contains`/`index_of` work
  on a `List`/`Table` too (element equality), not just a substring
  check. `to_str(value)` turns any value into a String, the same text
  `format("{}", value)` gives — except a `%cmd`'s output (`Bytes`),
  which becomes its text, so `%hostname | to_str | trim` and
  `%date | to_str | split(" ")` work (`format` shows `Bytes` as a
  `<N bytes>` summary). `to_int(str)`/`to_float(str)` parse a String into a number —
  otherwise there'd be no way to do arithmetic on a script's own `args`,
  which are always `String`; an unparseable input is an `ErrorVal`, not
  a hard error. `round(places, number)` rounds to a fixed number of
  decimal digits (half-away-from-zero, always a `Float`) — pipe into
  `format` for a String with guaranteed decimal precision, e.g.
  `number | round(2) | format("{}")`.

## Environment, cwd, and scripts

- `cd(path)` sets the working directory `%cmd` subprocesses run
  in — per-session state (like `bind`), not a real `chdir`, since every
  entry point into a session shares one process. `pwd()` reads it back
  in-process (no `%pwd` subprocess needed), falling back to the real
  `os.Getwd()` before the first `cd()`.
- `getenv(name)`/`setenv(name, value)`/`unsetenv(name)` read and write
  real files under `/env` — Plan 9's own convention (environment
  variables *are* namespace files), not hidden shell state. `getenv`
  of an unset variable is null (so `getenv("EDITOR") ?? "vi"` gives a
  default), of one set to empty is `""`, and an `/env` it can't read is
  an error value.
  `ls("/env/*")` to see what's there (or `glob("/env/*")` for just the
  paths) — a plain `%ls /env` won't work: `%cmd` hands a `Path`
  argument to the real external binary as a literal string, with no
  namespace resolution (`/env` has no real OS path at all). Since
  `/env` isn't bound from anywhere real, `%ls /env` fails with a clear
  error pointing at `checkout` rather than running at all; a namespace
  path that happens to coincide with an unrelated real file is the one
  case this can't catch (see the Design section's "No FUSE").
  `setenv("PATH", ...)` genuinely changes which binary `%cmd`
  resolves, not just what a subprocess sees about its own environment.
- A script's own arguments are visible as `args` (a `List` of `String`)
  — `9sh script.kyu foo bar` sees `args == ["foo", "bar"]`.
- `exit()` (or `quit()`) stops whatever is running: at the prompt it
  quits 9sh; in a script it ends the script; in a file run by
  `source()` or a startup file it ends just that file and the caller
  carries on; in a background `&` job it ends the job. In a script, the
  argument sets the exit status: none means 0, `exit(3)` exits 3 (0 to
  255), and `exit("disk full")` follows Plan 9's `exits()` — an empty
  string is success, any other string is the reason for a failure. A
  Unix status can't hold a string, so the reason is printed to stderr
  and the status is 1. Elsewhere the argument is accepted and ignored,
  so a file behaves the same whether it's run as a script or sourced.

## Remote hosts

Run a job on another 9sh, over mutual TLS, with no separate remote-job
protocol:

```
9sh> h := dial("otherhost:2049")
9sh> bind h, /n/otherhost
9sh> @otherhost { %sh "-c" "echo hi" & } | wait
```

The [guide's section 10](docs/guide.md#10-work-on-another-machine) walks
through the whole setup. In short, once per host:

1. **Let your machine in.** `9sh -fingerprint` on your machine prints
   its identity. Add it to the host's `~/.config/9/authorized-peers`
   with a permission: `<fingerprint> write` (`read` only looks;
   `propose` also writes files and runs programs, but can't delete or
   rename; `write` is everything). The host reads this file when its
   9sh starts.
2. **Start 9sh on the host** with `9sh -serve -listen :2049`: no
   prompt, it only serves, logging the host's fingerprint, each peer
   that connects or is refused, and shutdown (SIGINT/SIGTERM, which
   also kills its running jobs; SIGHUP is ignored and stdin never read).
   The guide shows how to keep it running with only your own user
   (`nohup`, tmux, cron) or as a systemd user service. Plain `9sh -listen :2049`
   in a terminal you keep open serves the same way, with a prompt.
3. **Dial it with its fingerprint** (`9sh -fingerprint` run *on the
   host*): `bind dial("otherhost:2049", "<its fingerprint>"), /n/otherhost`.
   9sh checks the host presents exactly that and remembers it in
   `~/.config/9/known-peers`, so later dials need only the address. A new
   host dialed without a fingerprint is refused in the TUI, with the
   fingerprint it offered shown so you can compare (the TUI owns the
   keyboard, so it can't ask); the plain `-repl` asks instead.

A program run on a host gets the host's environment (its `/env`) and
runs in the directory the host's 9sh runs in, never your local `cd()`
or `setenv()` — your `HOME` or `PATH` mean nothing there.
`ps(/n/otherhost/jobs)` lists the host's jobs, and
`attach(/n/otherhost/jobs/3)` picks up a `&pty` session there by path.

`@host { ... }` re-roots job creation at the bound remote's own `/jobs`
for the block — a "proxy job" is nothing more than that.

The operand is a mount point, a `Path` like `bind`'s destination, so it
can be given three ways: `@host` is shorthand for `@/n/host` (always a
literal name, never a variable lookup), `@/path { ... }` names any mount
(including hosts with a `-` or `.` in the name, which a bare identifier
can't spell), and `@(expr) { ... }` takes any expression that evaluates
to a `Path`, so the target can be computed. That is what makes a command
on a set of hosts possible:

```
9sh> hosts := ["web1", "web2", "db1"]
9sh> hosts | each { |h| bind dial(h + ":2049"), /n + h }
9sh> jobs := hosts | each { |h| @(/n + h) { %uptime & } }
9sh> jobs | each { |j| j | wait }
```

`hosts_run` does that in one step, in parallel, with a row per host
(`host`, `ok`, `exit_code`, `output`, `error`) — an unreachable host is
a row with `ok: false`, not a failure of the whole run:

```
9sh> hosts_run(hosts, { %uptime }) | where { |r| !r.ok }
```

A host can be a bound name (`"web1"`), a mount `Path`, or an address
dialed just for the call (`"web1:2049"`). Everything runs in a private
copy of the namespace, so nothing it binds is left afterwards. Pass
`false` as a third argument to go one host at a time.

`/n + h` is `Path + String`: it appends a segment, exactly like
`join_path(/n, h)`. The `Path` goes on the left — a `String` is never
implicitly turned into one — and `Path + Path` keeps meaning namespace
union (`/a + /b`).

`dial` also reaches a local Unix-domain-socket 9P server — no TLS, no
identity, the socket's own file permissions are the trust boundary:

```
9sh> h := dial("/run/user/1000/9ed/12345.sock")
9sh> bind h, /n/9ed
```

And a 9sh can serve its own namespace the same way, for another local
9sh (or any 9P-aware app) to dial back into:

```
$ 9sh -listen-unix /run/user/1000/9sh/main.sock
```

restricted to connections from your own user (permission bits plus an
`SO_PEERCRED` check) — see [Local namespace access](#local-namespace-access)
below. Anything `9sh -listen-unix` spawns as a job can find its way back
in with zero configuration: the socket path is exported to it as
`$_9SH_UNIX_SOCK`.

That same socket is also what [`9mux`](https://github.com/sandgorgon/9mux)'s
native 9P-browsing pane points at for a live, in-memory-fast view of
this namespace from outside the process — a directory listing (for
`/local`, `/config`, `/session`, ...), or a job table (with a wait-
driven auto-refresh and a kill keybinding) when the target looks like
`/jobs`:

```
# ~/.config/9mux/config
jobs = browse unix:/run/user/1000/9sh/main.sock
```

Drop `common.ky` / `hosts/<hostname>.ky` under `~/.config/9/ns` and 9sh
runs them at startup, against the same environment, for persistent bind
rules/aliases/env defaults — see [Design](#design) and
[Coming from bash/zsh](#coming-from-bashzsh-there-is-no-current-directory)
below.

## Coming from bash/zsh: there is no current directory

The single easiest wrong assumption to carry over from a Unix shell is
that `/local` (or wherever you've `bind`ed things) is "where you are,"
the way `$PWD` is. It isn't, and the difference is structural, not
cosmetic:

- **The namespace has no cwd.** Every namespace path — a `bind` target,
  `glob(...)`, `checkout(...)`'s first argument, anything typed as a
  `Path` — is always a full path from the namespace root. There's no
  implicit context a partial path resolves against, so "what's my
  current directory in the namespace"
  isn't a question with an answer; it's a category error, like asking
  for the current directory of a URL.
- **`/local` is a bootstrap convenience, not a home.** At startup 9sh
  grafts the real OS directory it was launched from onto `/local`,
  purely so a brand-new session has *something* real and browsable —
  not because `/local` is a designated place you're meant to work from.
  It's one bind among any others you make, with no special status once
  you've made your own.
- **`cd`/`pwd` are real, but they're not about the namespace.** External
  Unix binaries (`%cmd`) genuinely need a process cwd to run in —
  that's an OS-level fact 9sh can't paper over — so `cd(path)`/`pwd()`
  give them one. It starts out equal to `/local`'s target (both come
  from the same `os.Getwd()` at launch), which is exactly what makes the
  two feel like the same concept. They aren't: rebinding `/local` never
  moves `cd`'s cwd, and `cd()` never touches `/local`'s bind. Treat `cd`
  as configuration you hand to subprocesses, not as "where you are."
- **Practical upshot:** always write full namespace paths. There's no
  relative-path shorthand to reach for, and syntactically a `Path`
  literal must start with `/` — `bind fdir, /local/f` doesn't parse as
  "bind the fdir next to me"; `fdir` there is a reference to an
  undefined variable. `join_path(base, ...segments)` takes the
  retyping-the-whole-thing edge off that without smuggling in a cwd:
  `work := /local/some/project` once, then `join_path(work, "sub")` as
  often as you like — `base` still has to already be a fully-qualified
  `Path`, so this only ever shortens repetition of a root you already
  spelled out, never resolves against implicit state. `path(str)`
  crosses the same `String`/`Path` boundary the other way: dynamically
  built path text (`format(...)`, `split`/`join`, ...) has no way to
  reach `bind`/`checkout`/`stat`/`join_path`'s base without it, since
  all of those hard-require an actual `Path`, never a `String` — same
  as `dial`/`dir` hard-require a `String`, never a `Path`, in the
  opposite direction. Both crossings are always an explicit function
  call, never an implicit guess based on what a value looks like.
  `base + "segment"` is `join_path(base, "segment")` for one segment
  (`/n + name`) — the `Path` goes on the left, since a `String` on the
  left is `String + String`; `Path + Path` stays namespace union.
- **Handing a namespace path straight to `%cmd` is caught, not
  silently wrong.** The natural first mistake this mental model
  produces — `%cat /local/foo`, treating `/local` like a real directory
  a legacy binary can just open — errors with a hint to use `checkout`
  instead of reaching the binary as a meaningless literal string. Tab
  completion (inside a bare `Path`) offers both real filesystem and
  namespace entries, which is exactly how this mistake tends to get
  typed in the first place. Two exceptions: a fullscreen program
  (`vim`, ... — see `fullscreen_programs`) gets a namespace-only `Path`
  checked out and written back automatically instead of erroring, and a
  native program (`9ed`, ... — see `native_programs`) gets the `Path`
  passed through as its literal path text, untouched, trusting the
  program to resolve it itself — a native program also doesn't need the
  `%` sigil at all, callable bareword like a builtin.

### Example: a starter `common.ky`

A namespace layout is something you build up yourself via dotfiles,
same as a `.bashrc`'s aliases and `PATH` — there's no single blessed
default. A minimal starting point:

```
# ~/.config/9/ns/common.ky — run once at every 9sh startup

# Give the launch directory a name that isn't the bootstrap default.
bind /local, /work

# dir(path) wraps any host directory into a bindable value — the local
# sibling to dial(addr) — so this isn't limited to subtrees of wherever
# 9sh happened to launch from. bind it once at a short namespace path,
# then join_path builds further namespace paths off that alias instead
# of retyping the host path each time.
bind dir("/u/some/long/path"), /std/projects
bind join_path(/std/projects, "locn"), /std/locn

# Best-effort: if nothing's listening yet, this bind fails and
# dotfiles.Load reports one startup warning — it never blocks the
# rest of common.ky or hosts/<hostname>.ky from running.
bind dial("/run/user/1000/9ed/main.sock"), /n/9ed
```

```
# ~/.config/9/ns/hosts/build-box.ky — only run on that one host

bind dial("ci.internal:2049"), /n/ci
```

`dir(path)` requires an absolute host path (kyu has no "current
directory" to resolve a relative one against — see above) and, like
`dial`, returns an ordinary `ErrorVal` rather than aborting if the path
doesn't exist.

## Startup sequence

Every mode (the interactive TUI, the plain `-repl`, a script, or
`-serve`) shares one bootstrap, in this order, before any of your own code runs:

1. `/jobs` is bound (the job manager).
2. `/local` is bound — `dirfs` over the real directory 9sh was launched
   from.
3. `-listen`/`-listen-unix`, if either flag was passed, start serving
   this namespace out (`-listen` optionally narrowed by `-listen-root`/
   `-listen-ro`). `-listen-unix` also exports
   `$_9SH_UNIX_SOCK` into 9sh's own process environment, so every job
   it spawns inherits it with zero configuration.
4. `/env` is bound — a one-time snapshot of `os.Environ()`, taken
   *after* step 3 so a job reading `/env` also sees
   `_9SH_UNIX_SOCK`. It's a snapshot, not a live view: `setenv()`
   writes into this snapshot, not into 9sh's real process environment.
5. `/config` is bound — `~/.config/9/config/config.ky` is seeded with
   defaults (`fullscreen_programs`, `native_programs`, `history_mode`,
   `job_output_limit`, `finished_jobs_limit`, `transcript_limit`) the
   first time only; an existing file is never overwritten (a setting it
   doesn't list gets its default).
6. `/ns` is bound — a read-only view of this namespace's own binds
   (`/ns/binds`, `/ns/binds.json`, `/ns/log`, `/ns/log.json`); see
   `binds()` and `bind_log()`.
7. `/session` is bound — best-effort (needs `9vcs` on `PATH` and a home
   directory); the directory is still bound even when the recorder
   itself couldn't start, so past history stays readable as plain
   files either way.
8. The shared kyu `Env` is created, with everything above already
   live in the namespace.
9. **`config.ky` runs** (`~/.config/9/config/config.ky`) — settings
   like `fullscreen_programs`/`native_programs`.
10. **Dotfiles run**: `~/.config/9/ns/common.ky`, then
   `~/.config/9/ns/hosts/<hostname>.ky`, against that same `Env`.

Two things fall out of running in exactly this order:

- **Settings are in scope before dotfiles run.** `config.ky` (step 9)
  runs before dotfiles (step 10) specifically so a dotfile can *extend*
  `fullscreen_programs`/`native_programs` (`native_programs :=
  native_programs + ["mytool"]`) instead of having to redeclare the
  whole list.
- **The host file overrides common, because it loads second.** Both
  files run against the same `Env`, so a variable redefined in
  `hosts/<hostname>.ky` simply shadows whatever `common.ky` set —
  there's no merging.

There are three separate, independently-optional files/directories
under `~/.config/9`, not one: `config/config.ky` (settings, auto-seeded
once), `ns/common.ky` + `ns/hosts/<hostname>.ky` (namespace recipes,
never auto-created — a fresh install has none of these), and
`session/` (auto-managed history, not meant to be hand-edited). None of
steps 3 through 10 are fatal to starting the shell on their own: a
missing `9vcs`, no home directory, or a syntax error in `config.ky`/
`common.ky`/`hosts/<hostname>.ky` each print one warning to stderr and
are otherwise skipped — a broken `common.ky` doesn't even block a
working `hosts/<hostname>.ky` from still loading. Only `-listen`/
`-listen-unix` failing to bind is fatal, since you explicitly asked to
serve on that address.

Steps 9-10 (`config.ky`, then `common.ky`/`hosts/<hostname>.ky`) are also
callable again at runtime, without restarting 9sh: `source_config()`
re-runs them against the current session, additively — a plain `bind`
already defaults to replacing whatever's at its destination, and a `:=`
redefinition is an ordinary overwrite, so this is exactly "pick up my
dotfile edits" with no special-casing. `reset_config()` is its
fresh-start sibling: it first clears every `:=`-defined variable and
unbinds every namespace entry outside `/jobs`/`/local`/`/env`/`/config`/
`/session`/`/ns` (those six are 9sh's own process bootstrap, not something
the startup configs own, so a reset leaves them alone), then does
exactly what `source_config()` does — so a bind rule or variable you've
since removed from a dotfile actually disappears, instead of surviving
from a previous load the way plain `source_config()` would leave it.

One limitation: `reset_config()` never touches those six roots at all,
so a layer a dotfile binds *onto* one of them survives a reset — an
explicit `before`/`after` layer (`bind dir("/x"), /local, after`), or a
plain replacing bind, which also leaves the bootstrap layer it replaced
gone. A bind at any other path is reset as described. To keep a
dotfile's binds resettable, bind them at a path outside the six; if a
layer has already landed on one, restart 9sh, which starts clean. (The
six can't be rebuilt from inside a running session: `/jobs` holds live
job records, and `/local`, `/config` and `/session` depend on paths and
state the shell only has at launch.) One more consequence: a layer on one of
the six whose *source* is another namespace path outside them empties
out on a reset, because that source gets unbound — give such a layer a
`dir(...)` or `dial(...)` source instead.

## Using the interactive TUI

Run `9sh` with no arguments in a real terminal and you land in the
interactive TUI — 9sh's primary, default way to work, not a fallback.
It's always exactly one kyu session filling the whole screen, by
design: for a real multi-pane terminal (9sh alongside a shell, or
several 9sh sessions side by side), see
[`9mux`](https://github.com/sandgorgon/9mux) instead, a separate
project this binary doesn't host itself. The same keybinding reference
below is built into 9sh: press `?` at an empty prompt any time.

The TUI also sets your terminal's window title, which is what a
terminal tab or a 9mux pane shows: `9sh` while idle, and
`9sh: <command>` while something runs (the first line of what you
typed). While a fullscreen program such as `vim` or an `ssh` session
runs, its own title is shown instead, if it sets one. When 9sh exits,
the terminal's previous title comes back (on terminals that keep a
title stack, which most xterm-compatible ones do).

| Key | Does |
|---|---|
| `Enter` | Submit, or keep editing if brackets are still open |
| `Tab` | Complete the identifier before the cursor (variables, builtins, keywords) — right after a `%` sigil, an external command name from `PATH`, or for a path-form name (`%./`, `%../`, `%/`) directories and executables from the real filesystem, relative ones against `cd()`'s directory; inside a bare `Path` literal, entries from both the real filesystem and the attached namespace, merged — fills the longest common match, cycles through candidates on repeated `Tab` |
| Ctrl+R | Reverse history search (bash's reverse-i-search) — type to search, `Enter` runs the match immediately, `Esc` loads it into the input line without running it; `↑` (or Ctrl+R again) steps to an older match, `↓` to a newer one |
| `←`/`→`, Ctrl+`←`/`→` | Move the cursor by character / by word |
| `Home`/`End`, Ctrl+A/Ctrl+E | Jump to the start/end of the current line |
| `Backspace`/`Delete` | Delete before/after the cursor |
| Ctrl+W | Delete the word before the cursor |
| Ctrl+U / Ctrl+K | Delete to line start / delete to line end |
| Ctrl+L | Clear the transcript (bash/zsh/readline convention) — history (Up/Down, Ctrl-R) is untouched; `history_clear()` clears that separately |
| `↑`/`↓` | Move between the lines of a multi-line input; from its first/last line, recall the previous/next submitted input (a recalled multi-line entry is walked line by line on the way past it) |
| `PageUp`/`PageDown`, mouse wheel | Scroll the transcript, independent of the input line |
| Ctrl+C | Copy the whole transcript — or, while a foreground `%cmd` or kyu evaluation (e.g. `while true {}`) is still running, interrupt it instead |
| Alt+C | Copy only what's currently visible on screen |
| Alt+Z | Toggle wrapping long lines — on by default; off cuts them off at the right edge instead. Display only: it rewraps everything already on screen, and copied text never gets a line break at a wrap point. If something else claims Alt+Z first (macOS's Option key typing `Ω` unless set to act as Meta, the NVIDIA overlay on Windows), `wrap(false)` / `wrap(true)` do the same thing and `wrap()` reports the current setting |
| paste | Inserts at the cursor |
| `?` at an empty prompt | Toggle the built-in help screen (`?`, `q` or `Esc` also close it) |
| Ctrl+D (at an empty prompt) | Quit 9sh — bash/zsh's own "EOF at an empty prompt exits" convention. Typing `exit()` or `quit()` does the same |

Help is bound to `?` rather than a function key on purpose: terminal
emulators keep function keys for themselves (xfce4-terminal binds `F1`
to its own Help menu and never forwards it), so no function key is
bound anywhere in 9sh. `?` is an ordinary character, so no terminal
intercepts it, and it can't clash with anything you're typing — no kyu
statement starts with `?` (it's the postfix error-check operator, as in
`f()?`), and anywhere else on the line, or inside an open multi-line
block, `?` just types a `?`.

Ctrl+C is "copy all" only while idle — the conventional terminal split:
it interrupts whatever's currently running instead, the same as any
other shell, and is free for something else (copying) once nothing is.
This isn't the Ctrl+Shift+C you might expect from a desktop terminal
either way: most terminal emulators (this one's own standing test
target, gnome-terminal/VTE, included) send the identical byte for
Ctrl+C and Ctrl+Shift+C on a plain letter key — only a kitty-keyboard-
protocol-aware terminal can tell them apart, which isn't something to
assume. Alt+C for "just the visible part" sidesteps that ambiguity
entirely (and is unaffected by any of this — it isn't overloaded with
interrupt the way Ctrl+C is).

The input line is syntax-highlighted live as you type (keywords,
strings, numbers, paths, and the `%`/`@` sigils each get their own
color). Once submitted, an input line is shown plain. Results use the
same colors, except a plain string result or a `%cmd`'s raw output,
which stay plain.

No undo/redo — a deliberate scope cut for a REPL input line, not a
general text editor.

History (Up/Down, Ctrl+R) is also reachable from kyu itself: `history()`
returns it as a `Table` (`index`, `text`), pipeable like `vars()`/`ps()`;
`history_delete(index)` removes one entry by the index `history()`
showed you (reporting whether one existed there, `unset`'s own
convention); `history_clear()` removes all of it. All three are
TUI-only — the plain `-repl`/script entry points have no recall history
to manage. `history_mode := "unique"` (default `"all"`, set in
`config.ky`/`common.ky` the same way as `fullscreen_programs`) removes
any earlier occurrence of an identical line before appending a new
submission, so history never holds two copies of the same command and
Ctrl+R search stays decluttered.

Running a fullscreen program (`vim`, `top`, `ssh`, ... — see
`fullscreen_programs` above) hands the whole screen and keyboard to it
directly until it exits; a namespace-only `Path` argument is checked
out and written back automatically, no `checkout()` call needed. Mouse
wheel and `PageUp`/`PageDown` scroll its scrollback too (up to 10,000
lines), unless the program manages its own full-screen display (`vim`,
`htop`, `less`, ...), in which case those keys go to it as normal.

## Local namespace access

`dial(addr)` and `-listen`/`-listen-unix` are two ends of the same
mechanism — reaching a namespace that isn't your own — split by whether
the other end is on this machine or somewhere else:

| | Same machine | Different machine |
|---|---|---|
| **Reach in** (`dial`) | `dial("/path/to.sock")` or `dial("unix:/path")` | `dial("host:port")` |
| **Serve out** | `-listen-unix path` | `-listen host:port` |
| **Trust** | this user's UID only | mutual TLS + `9auth` identity, TOFU-pinned |

Cross-machine traffic (`-listen`/`dial("host:port")`) always goes over
mutual TLS: both sides present their standing `9auth` identity
(`~/.config/9/identity.{key,cert}`, generated on first use), and an
unrecognized peer's fingerprint is trusted once — given to `dial` as
its second argument, or confirmed at the plain REPL's prompt — and
remembered (`~/.config/9/known-peers`); a later mismatch is always a
loud refusal, never a silent pass. Only fingerprints listed in
`~/.config/9/authorized-peers` can attach at all; `9sh -fingerprint`
prints the one to list.

**Serving less than everything.** By default `-listen` exposes the
whole namespace to an authorized peer — `/env` (your environment
variables, secrets included), `/jobs`, and any remote mounts too.
`-listen-root PATH` serves only that namespace path, as the peer's own
`/`: `9sh -listen host:2049 -listen-root /work` shows a peer `/work`'s
contents and nothing else, and `..` can't climb out of it. Add
`-listen-ro` and the peer can read what's exposed but never change it
(open-for-write, create, remove and rename all fail); `-listen-ro` on
its own makes the whole namespace read-only. `PATH` is resolved when a
peer connects, not at startup, so a directory a dotfile binds later is
fine; one that isn't bound then is a refused attach, not a startup
error. Both flags apply to `-listen` only: `-listen-unix` stays whole on
purpose, since jobs reach it through `$_9SH_UNIX_SOCK` and tools like
9ed need the full namespace, and its trust boundary is your own UID.

Same-machine traffic (`dial` on a path, `-listen-unix`) skips all of
that by design: a Unix socket's own file permissions are already the
trust boundary, the same one a local directory bind (`/local`) sits in.
`-listen-unix` reinforces it two ways — the socket file is `chmod`'d
`0600` regardless of your umask, and every connection is checked via
`SO_PEERCRED` against your own UID and dropped on any mismatch, so
nothing short of your own user (or root) can attach. That access is
intentionally *not* scoped down to local-only content: a connection is
trusted to see the whole namespace as assembled, remote binds included
— the same way connecting to `ssh-agent` lets you use whatever remote
hosts its loaded keys are already trusted by, not just local ones.

A Unix socket path is capped at 108 bytes by the OS
(`sockaddr_un.sun_path`); keep it short — somewhere under
`$XDG_RUNTIME_DIR` is the usual choice.

## Status

Pre-1.0 (`v0.26.1`). The full v1 build-order plan (namespace
core, jobs, kyu, an interactive TUI, session history, remote namespace/
auth, dotfiles sync) is implemented and covered by real tests — real 9P
traffic over Unix sockets and TCP, real subprocess execution, real
mutual-TLS handshakes between distinct identities, `-race` clean
throughout, and every phase additionally exercised through the actual
built binary, not just `go test`.

9sh's interactive TUI used to be a full multi-pane multiplexer
(package `pane`) — several real bugs (invisible keyboard focus on
launch, blank control-strip/title-bar chrome, an invisible cursor,
stale content surviving a window resize, a resize floor with no room
to actually shrink) were found and fixed through substantial real
hands-on use, not caught by any headless `tui.App` test, and pane
management grew well past the original v1 scope (a real 2D tiling
tree, maximize/zoom, per-pane box-drawing frames, two more namespace-
aware panes for jobs and session history). That generic multi-pane
capability has since moved to its own project,
[`9mux`](https://github.com/sandgorgon/9mux) — 9sh itself now ships a
single-screen interactive TUI (package `replui`) with everything that
was always specific to *it* (the full kyu REPL line editor: cursor
movement, history recall, kill commands, paste, independent scrolling,
clipboard copy, live syntax highlighting, a built-in help screen — see
[Using the interactive TUI](#using-the-interactive-tui)) and nothing
that was only ever about hosting several panes at once. See `9mux`'s
own README for the split's full rationale, including the native 9P-
browsing pane (shipped as of `9mux` `v0.1.0`) that generalizes the old
job-viewer/namespace-browser/session-viewer panes' capability — point
it at a running 9sh's `-listen-unix` socket for a live directory
listing or job table, no dependency on 9sh as a Go library either way.

Getting close to usable as an actual daily driver, not just ready for
hands-on testing — but the kyu language itself is still young enough
that rough edges are expected there. Proxy-job (`@host{}`) session
recording now has a local-side linking record (host, remote job id,
argv, exit/signal, alongside the ordinary entry the remote peer's own
session repo already logged for it); the remote-namespace ACL model
gained a `propose` permission tier (enough to write/create, short of
remove/wstat) and `ListenWithRootPerms`, scoping a distinct
authorized-peers file to one exported root instead of only the single
global allowlist `Listen` alone still uses. A `native_programs` kyu
variable now lets an external program that's itself namespace-aware
(`9ed` and `9vcs` by default) be called bareword — no `%` sigil — with
the same transparent namespace-path handling `fullscreen_programs`
gets; see "Three call-name categories" in Design below.

`dial`/`bind` and a new `-listen-unix` now cover the same-machine half
of namespace access without any TLS/`9auth` overhead — see
[Local namespace access](#local-namespace-access) — closing the gap
where a purely local 9P server or reader had no lighter-weight option
than the full remote-peer trust machinery.

## Design

- **No FUSE.** Namespace transparency is userspace-only, through three
  interop tiers: anything linking `9p`'s client gets full transparency
  for free; classic Unix pipeline tools need nothing beyond stdin/
  stdout; tools needing a real seekable path use `checkout` to
  materialize a subtree to a scratch directory and write back on close.
  A `Path` argument handed straight to `%cmd` that only resolves
  in the namespace, not on the real filesystem, is caught with an error
  pointing at `checkout` rather than reaching the external binary as a
  meaningless literal string — the one case this can't catch is a
  namespace path that happens to alias an unrelated real file, since no
  FUSE means there's no way to tell the two apart from outside. A
  fullscreen program (`fullscreen_programs`, e.g. `vim`) is the third
  tier automated: `checkout`'s own materialize-and-write-back runs
  transparently around it instead of erroring.
- **Three call-name categories, one of them config-driven.** Everything
  callable in kyu is either a language builtin (`where`, `format`, no
  namespace/OS involvement), a namespace app (`cat`, `cp`, `rm`, `mv`,
  `stat`, ... — in-process Go functions that touch the namespace,
  already called bareword), or an external program reached with `%`
  (Bytes-only, legacy). A fourth spelling of the third category —
  `native_programs` — is for external programs that are themselves
  namespace-aware: `9ed` was the first, `9vcs` (its `-C <path>` flag,
  as of 9vcs v0.1.7) is the second. Listed there, each is callable
  bareword like a namespace app with no `%`, and given a namespace-only
  `Path` argument as its literal path text, untouched, instead of
  `%cmd`'s ordinary error — no `checkout`, no scratch copy; the program
  is trusted to dial 9sh's namespace socket and resolve the path itself
  (see 9ed's own `nsopen.go`: an absolute path is tried as a literal
  namespace `Walk` first, a relative one is rooted at `/local`, and
  either falls back to a real OS path only if the namespace doesn't
  claim it). Extend it the same way:
  `native_programs := native_programs + ["mytool"]`. An existing
  identifier (a builtin, or anything already defined) always wins over a
  same-named `native_programs` entry, silently — matching how
  PATH-resolved `%cmd` names already coexist with kyu identifiers with
  no collision today.
- **Structured pipes.** Records and tables flow through `|` by default
  (nushell/PowerShell-style); `%` marks a call into legacy/external
  Bytes-land.
- **One identity, one trust decision.** `9auth`'s per-install Ed25519
  identity and TOFU peer trust cover 9vcs sync, remote namespace mounts,
  and proxy jobs alike — mutual TLS authenticates once at the transport
  layer, so `Tattach`'s `uname` is never a client-asserted string.
- Package doc comments throughout (`ns`, `job`, `kyu/eval`, `remote`,
  `session`, `dotfiles`, `config`, `replui`) go into the "why," not just
  the "what," for anyone picking a subsystem apart.

<!-- 9-family:start (the same text is in every 9-family README; edit all of them together) -->
## The 9 family

This repository is one of a set of programs and libraries that bring
Plan 9's ideas (everything is a file, a per-process namespace built
with `bind`, and the 9P protocol between programs and machines) to an
ordinary Linux or macOS terminal. Each one is useful alone.

| Repository | What it is |
|---|---|
| [9sh](https://github.com/sandgorgon/9sh) | A login shell with a per-process namespace and the kyu scripting language. The others meet in its namespace. **Start here.** |
| [9mux](https://github.com/sandgorgon/9mux) | A terminal multiplexer whose panes can also browse a 9P server: files, 9sh's jobs, its history. |
| [9ed](https://github.com/sandgorgon/9ed) | A text editor that shows a file as cards (functions, sections) and reads and writes through 9sh's namespace. |
| [9vcs](https://github.com/sandgorgon/9vcs) | Version control for a small team, built on 9P, with no hosting platform. |
| [9ramfs](https://github.com/sandgorgon/9ramfs) | An in-memory 9P file server: scratch space to bind into 9sh or share with another machine. |
| [9p](https://github.com/sandgorgon/9p) | The Go library for the 9P protocol that all of them use (client, server, namespaces), plus the small `9pc` and `9ps` tools. |
| [9auth](https://github.com/sandgorgon/9auth) | The Go library for the identity and peer trust they share for mutual TLS between machines. |
| [tui](https://github.com/sandgorgon/tui) | The Go terminal-UI library that 9sh, 9mux and 9ed are drawn with. |

**Getting started:** install 9sh first and read its
[guide](https://github.com/sandgorgon/9sh/blob/master/docs/guide.md),
then add the others as you need them.

**Versions that work together.** Use the latest release of each, and
upgrade them together: they talk to each other over 9P, and not every
mix of old and new releases works. When a release needs a newer version
of another, its changelog says so. The exact versions last tested
together are in
[9ramfs's end-to-end tests](https://github.com/sandgorgon/9ramfs/blob/develop/e2e/go.mod).
<!-- 9-family:end -->

## Testing

```
go build ./...
go vet ./...
go test -race ./...
```

## License

MIT — see [`LICENSE`](LICENSE).
