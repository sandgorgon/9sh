# Changelog

All notable changes to this project are documented in this file.

The format follows [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project intends to follow [Semantic Versioning](https://semver.org/)
once a first tagged release is cut.

## [Unreleased]

### Breaking

- **Pipes stream.** Items move through `a | b | c` as they are produced,
  instead of each stage running to its end and handing over everything.
  What can change for a script:
  - Side effects in different stages interleave: `echo` in two stages
    prints per item, not per stage. To get the old order, keep the first
    part in a variable (`xs := a | b`, then `xs | c`).
  - A command that can't start is the result of the whole pipe, where a
    later stage sometimes got the error as data (`%nosuch | to_str` was a
    String). Handle it with `??`, or in a function of your own.
  - A command whose reader has enough is stopped with SIGPIPE, as in any
    shell. To let it finish, collect it first: `x := %cmd`.
  - `find` gives matches directory by directory, in name order.
- **The prompt shows a pipe's items one per line**, as they arrive:
  `[1, 2] | each { _ * 2 }` prints `2` and `4`, not `[2, 4]`, also as a
  script's last statement. To print the list, keep it: `x := ...`, then
  `x`.
- **`/jobs` keeps only each job's recent output**, so `j.stdout` of a
  `%cmd &` gives at most the last `job_output_limit` bytes (1 MiB). Send
  it to a file to keep all of more than that. Pipes and variables get
  all of a command's output, as before.
- **`pty_output_limit` is now `job_output_limit`**, and covers every job.
  Rename it in `config.ky`.
- Background kyu code (`{ ... } &`) whose value is bigger than
  `job_output_limit` fails, since its value is only in `/jobs`. Write it
  to a file in the block.
- Commands on a host (`@host { %cmd }`) need this version of 9sh on that
  host too. Update both.

### Added

- A command's output is shown while it runs: `%make` shows its progress,
  in the TUI, `-repl`, scripts and `-c`. Page Up and Page Down work
  meanwhile.
- `%a | %b` runs both at once, and endless input works:
  `%yes | %head`, `%tail "-f" "log" | where { ... }`,
  `range(1, 1000000000) | first`. From a host too:
  `@web { %tail "-f" "log" } | where { ... }`.
- List functions take text, line by line: `%ls | where { _ |
  contains("go") }`, `cat(/local/log) | count`. This was an error. `lines`
  does it by name: `files := %ls | lines`.
- `transcript_limit` (default 10000; 0 = no limit): how many lines the
  TUI's transcript keeps, holding at most 2 MiB of text. It used to grow
  until Ctrl+L, taking memory and making every redraw slower.

### Changed

- A job record no longer shows the job's environment, which can hold
  passwords and tokens, and which starting a job with `&` printed every
  time. `j.env` still gives it.
- Showing the record of a running job doesn't wait for it to finish.

### Fixed

- A command printing without end (`%yes`) could take all memory. Now only
  collecting it can.
- Piping a large value into a command that ends without reading all of
  it (`big | %true`, `big | %head`) no longer hangs.
- Killing a job whose command had started others no longer leaves it
  running until those end too.
- `/jobs/N/status` read in several parts while it changed could come out
  garbled.

## [0.26.1] - 2026-12-11

### Changed

- Requires tui v0.20.0. Its new way for an app to own every color is
  opt-in, and 9sh doesn't use it: the TUI keeps your terminal's own
  text and background colors, as before.

## [0.26.0] - 2026-12-11

### Changed

- **`getenv` of an unset variable is null, not `""`.** `getenv` now
  tells apart the three cases `/env` already distinguishes: a variable
  set to a value (that string), set to empty (`""`, an empty file) and
  unset (null, no file). So `getenv("EDITOR") ?? "vi"` defaults only
  an unset variable, like a shell's `${EDITOR-vi}`, and
  `if getenv("X") { ... }` asks whether X is set (it was always true
  before, since `""` is true). Failing to read `/env` at all is now an
  error value instead of a silent `""`, so `?` stops on it.

  **This can break a script:** one that tests `getenv(x) == ""` to mean
  "unset" no longer matches, and `"port " + getenv("PORT")` is now an
  error for an unset `PORT` instead of `"port "`. Write
  `getenv(x) ?? ""` to get the old value. Programs started with `%cmd`
  see the same environment as before.

## [0.25.0] - 2026-12-11

### Added

- **`echo`**, which prints a line: `echo("total:", n)`, or
  `x | echo`; `echo()` prints an empty line. Until now a script had no way to print
  as it ran: it showed only its last value, and a `%echo` inside it was
  captured and dropped. `echo` prints as it runs, in a script, `-c`,
  `-repl` or the TUI's transcript; in a background job it goes to the
  job's stdout, and in `hosts_run` to that host's `output`. Like every
  kyu function it takes parentheses: `echo "hi"`, the shell's spelling,
  is a parse error that shows `echo("hi")`, rather than two statements
  that silently print nothing.
- **`_`, a block's one argument.** A block with no `|params|` that is
  called with one argument gets it as `_`:
  `ls("/code/*") | where { _.size > 1000 }` is
  `where { |f| f.size > 1000 }`. A nested block's `_` is its own. Every
  such call was an error before, so no working script changes; calling
  a parameterless block with two or more arguments still is one, and
  its message now mentions `_`. `hosts_run` passes the host to such a
  block too.
- **`??`, a default.** `a ?? b` is `a`, unless it is null or an error
  value, in which case it is `b`, evaluated only then:
  `to_int(s) ?? 0`, `capture(line, re) ?? []`,
  `xs | first ?? "none"` (it is looser than `|`). A hard error on the
  left, such as a misspelled field, isn't caught. `x ?? 5` used to
  parse, silently, as `x??` followed by a separate statement `5`.
- Reference entries for the operators (`+ - * / %`, comparisons,
  `&& || !`, `??`, `?`, `|`, precedence and what counts as false) and for
  blocks; the guide covers `echo`, `_` and operators; a new example,
  `examples/13_echo_and_shorthand.ky`; and CONTRIBUTING.md.

### Changed

- `9sh -version` reports the module version for a `go install` build
  instead of `dev`.
- Requires 9p v0.12.3, 9auth v0.2.1 and tui v0.19.1 (documentation
  releases; nothing in 9sh changes).
- The README describes the rest of the 9 family.

## [0.24.3] - 2026-12-11

### Changed

- Requires 9p v0.12.2. A `dial()`ed server's error for a name deep in
  a path now says why the lookup failed (permission denied, say)
  instead of always "not found", and passes through the namespace with
  its errno. 9p's server, which serves 9sh's namespace, also no longer
  moves a client's fid when a walk stops part-way.

## [0.24.2] - 2026-12-10

### Changed

- Requires 9auth v0.2.0. Nothing in 9sh changes: v0.2.0 only adds
  `LoadFrom`, and moving now keeps the family on one 9auth version
  ahead of 9ramfs's `-tls` listener.

## [0.24.1] - 2026-12-10

### Changed

- `-listen-unix` and `remote.ListenUnix` use 9p's shared `listen`
  package (also used by 9ramfs) instead of their own copy of the same
  code: the socket is still `0600`, peers are still checked against
  this user with `SO_PEERCRED` on Linux, and a stale socket is still
  replaced. Error messages about the socket now start with `listen:`.

### Fixed

- `-listen-unix` on a path that exists but is not a socket (a regular
  file, say) removed that file and listened in its place. It is now
  left alone and reported as an error.

## [0.24.0] - 2026-12-10

### Changed

- `dial()` asks remote servers for 9P2000.u (falling back to 9P2000
  when they don't speak it), so their errors keep their errno through
  the namespace: a 9P2000.u client of `9sh -serve`, such as 9vcs, can
  tell "file exists" or "does not exist" from a broken connection
  without matching messages. Messages are unchanged.
- Requires 9p v0.12.1, whose 9P2000.u wire format is not compatible
  with 9p v0.11.0 and older on 9P2000.u connections. Plain 9P2000
  clients are not affected.

### Fixed

- Listings of `/jobs`, a job's directory and the namespace root were
  always encoded as plain 9P2000, so a 9P2000.u client reading them
  from `9sh -serve` (another 9sh dialing with 9P2000.u, or 9vcs) failed
  with "trailing bytes after message". They now follow the connection.
- A directory of a bound remote listed through the namespace failed
  the same way when the remote and the reader spoke different 9P
  versions (fixed in 9p v0.12.1).

## [0.23.0] - 2026-12-10

### Added

- `-c PROGRAM [ARGS...]` runs a kyu program given on the command line
  instead of in a script file, with the same startup (config, dotfiles,
  binds), `args`, `exit()` and exit status as a script. It cannot be
  combined with `-repl` or `-serve`. For example,
  `9sh -c 'cp(/local/a.txt, /n/ram/a.txt)?'` copies a file into a bound
  server from another shell; the trailing `?` makes a failed copy exit 1.

### Changed

- A script or `-c` program whose final value is an error now exits with
  status 1 and prints the error to stderr. Before, it printed the error
  to stdout and exited 0, so a caller saw success. Errors from earlier
  statements are still ordinary values that don't change the status;
  end a call with `?` to stop there. A script that deliberately ends in
  an error value now exits 1.

## [0.22.2] - 2026-12-05

### Changed

- Upgraded tui to v0.19.0, which adds an undoable app-made edit to
  `TextArea`. 9sh doesn't use it, so nothing changes in how 9sh
  behaves.

## [0.22.1] - 2026-12-05

### Fixed

- The window title could stay on `9sh: <command>` after a quick command
  finished (in testing, 11 of 40 times): the two title updates could
  reach the terminal in the wrong order. 9sh now names its title through
  tui v0.18.0's `WindowTitler`, which writes it after each redraw.

## [0.22.0] - 2026-12-04

### Added

- The interactive TUI sets the terminal's window title, which is what a
  terminal tab or a 9mux pane shows: `9sh` while idle and
  `9sh: <command>` while something runs. A fullscreen program's own
  title (`vim`, `ssh`) is shown while it runs. The previous title comes
  back when 9sh exits. Requires tui v0.17.0.

## [0.21.3] - 2026-12-04

### Fixed

- Copying from a fullscreen program now reaches your clipboard. Inside
  the interactive TUI, programs like `vim`, an `ssh` session or an
  `attach()`ed job run in 9sh's own terminal emulator, which dropped
  their copies (the OSC 52 escape code they send to the terminal). 9sh
  now passes them on to your terminal. Programs can only write the
  clipboard this way, never read it. This comes from upgrading tui to
  v0.16.0, which also lets 9mux pass on 9sh's own `Ctrl+C`/`Alt+C`
  copies.

## [0.21.2] - 2026-12-03

### Changed

- Upgrades tui to v0.15.0, which adds tab stops to its text area. 9sh
  doesn't use that widget, so nothing changes in 9sh itself; this keeps
  it on the same tui as 9ed and 9mux.

## [0.21.1] - 2026-12-03

### Fixed

- In the TUI, a fullscreen program or an `attach()` session now scrolls
  its output down to the new bottom row after the window grows. Before,
  plain scrolling output stayed inside the old height, leaving blank
  rows below. This comes from upgrading tui to v0.14.2.

## [0.21.0] - 2026-12-03

### Added

- `hosts_run(hosts, { ... })`: runs a block on every host at once and
  returns one row per host, in order: `host`, `ok`, `exit_code`,
  `output`, `error`. A host is a bound name (`"web1"`), a mount `Path`,
  or an address dialed just for the call (`"web1:2049"`). An unreachable
  or unbound host is a row with `ok: false`; the others still run. It
  works in a private copy of the namespace, so hosts it dialed and binds
  the block made are gone afterwards. `false` as a third argument runs
  one host at a time, in your own scope; in parallel each host gets its
  own copy of your variables. The block can take the host as a
  parameter. Fullscreen programs are refused inside it.

## [0.20.0] - 2026-12-02

### Added

- `9sh -serve`: server mode. With `-listen` and/or `-listen-unix`, 9sh
  starts up as usual (config, dotfiles, binds), then has no prompt and
  only serves. It logs to stderr: the host's fingerprint and how to dial
  it, a warning when no peer is authorized, and each peer that connects
  (with its permission) or is refused. SIGINT or SIGTERM stops it,
  closing its listeners (removing the Unix socket file) and killing its
  running jobs; SIGHUP is ignored and stdin is never read, so it runs
  under systemd, nohup or `&`. The guide shows both ways to keep it
  running: with only your own user (`nohup`, tmux, a cron `@reboot`
  line), and as a systemd user service.
  Before, a host had to keep a 9sh prompt open, or feed `-repl` a stdin
  that never ended.

## [0.19.0] - 2026-12-02

### Added

- `pty_output_limit` (default 1 MiB): how much output a `&pty` job
  keeps. Older output is dropped, so a long-running terminal session
  (`htop`, a shell, on your machine or on a host serving `@host` jobs)
  no longer grows memory without end. `attach()` starts from the
  oldest kept byte and asks the program to redraw. Plain jobs keep all
  their output, as before. A job's status has a new `output_start`
  field saying where its kept output begins.
- `finished_jobs_limit` (default 100): how many finished jobs stay in
  `/jobs` and `ps()`. Before, every job stayed, with all its output,
  until 9sh exited. Jobs finished in the last minute are always kept,
  and a job record you hold keeps working after its job leaves the
  listing.
- Both are set in `config.ky` (new installs get them listed) or at the
  prompt, take effect at the next prompt, and accept `0` for no limit.
- `ctl signal WINCH`, to ask a pty job's program to redraw.
- A guide, [docs/guide.md](docs/guide.md), that teaches 9sh from the
  first launch to working on other machines from your terminal or 9mux
  pane, with every example run against a real 9sh. The README links to
  it from the top.
- A full reference, [docs/reference.md](docs/reference.md): every
  builtin, keyword, setting and TUI key, grouped by task. It's generated
  from the same text `help(name)` and the `?` screen show, and a test
  fails if it falls behind.
- `9sh -fingerprint` prints this install's identity fingerprint, the
  line a host needs in its `~/.config/9/authorized-peers`. Before, the
  only way to get it was `9vcs identity show`.
- `dial(addr, fingerprint)` connects to a new host only if it presents
  that fingerprint, and remembers it. Inside the TUI a new host can now
  be trusted at all: the trust question used to read from a stdin the
  TUI owns, so dialing a new host there hung. Now the TUI refuses with
  the offered fingerprint and the `dial(...)` line to use once you've
  checked it; the plain REPL still asks.
- `attach(/n/host/jobs/3)`: attach by a job's directory, to get back
  into a session after the record that started it is gone.
- `ps(/n/host/jobs)` lists a bound host's jobs.
- `help` and `fullscreen_programs` have reference entries, and `&pty`
  has its own; a test now fails if any builtin has none.
- The `?` help screen lists the Enter `~.` detach key and points to
  the guide.
- Release archives include `docs/` and `examples/`.

### Changed

- `to_str` turns a `%cmd`'s output (`Bytes`) into its text instead of a
  `<N bytes>` summary, so command output can go on into `trim`,
  `split` and the other string builtins. There was no way to do that
  before.

### Fixed

- A program run on a host (`@host { %cmd }`, `&`, `&pty` and fullscreen
  alike) got *your* environment and your `cd()` directory instead of
  the host's: your `HOME` and `PATH`, and a directory that may not
  exist there. It now gets the host's `/env` and runs where the host's
  9sh runs.
- `bind` with a failed `dial(...)` as its source said only "got error";
  it now says why the dial failed.
- `9sh -h` described the TUI as "the pane multiplexer".

## [0.18.0] - 2026-12-02

### Added

- A fullscreen program inside `@host { ... }` (anything in
  `fullscreen_programs`: `vim`, `htop`, `less`, ...) now runs on that
  host, shown in your terminal, TUI or 9mux pane, with no ssh. Before,
  it ran on your own machine. It gets every key, returns to the prompt
  when it exits, and sets `exit_code()`. Its arguments name the host's
  files.
- `&pty` works on a fullscreen program, for a session you can detach
  from and attach again: `j := @srv { %htop &pty }`, then `attach(j)`.

### Changed

- `attach()` detaches with Enter then `~.` (ssh's escape; `~~` sends a
  literal `~`) instead of Ctrl-], which is vim's jump-to-tag key.

### Fixed

- Detaching from `attach()` inside the TUI didn't work: Ctrl-] went
  straight to the job, so the only way back was ending it.
- In plain `-repl` mode, when an attached job ended, the prompt didn't
  come back until you pressed a key, and that key was lost. Now it comes
  back on its own.

## [0.17.0] - 2026-12-02

### Added

- `to_str(value)` turns any value into a String, the same text
  `format("{}", value)` gives (a String comes back unchanged). Works
  in a pipe too: `42 | to_str`.
- In the TUI, after Ctrl+R, Up steps to an older match and Down to a
  newer one. Ctrl+R again still goes older; before, there was no way
  back to a newer match.

### Fixed

- In the TUI, Up and Down no longer get stuck on a multi-line history
  entry. Before, once Up recalled one, neither key did anything. Up and
  Down now move between the lines of a multi-line input, and recall
  history only from its first or last line.

## [0.16.2] - 2026-12-01

### Fixed

- In the TUI, colors now work under WSL in Windows Terminal. Before,
  the terminal dropped every truecolor change, so the screen could show
  stale or missing colors. Programs run full screen (`%less` and the
  like) that set foreground and background colors in one sequence now
  show both correctly too. Both come from upgrading tui to v0.14.1.

## [0.16.1] - 2026-11-29

### Fixed

- In the TUI, keys sent as multi-byte escape sequences (arrows,
  Home/End, function keys) no longer risk arriving as `Esc` plus stray
  characters when the terminal splits a sequence across two reads,
  which is common behind Windows ConPTY (WSL under Windows Terminal).
  Terminal capability probing at startup, which this also affected,
  now works too. Both come from upgrading tui to v0.14.0.

## [0.16.0] - 2026-11-17

### Added

- Tab completes a `%cmd` named by a path: `%./bu`, `%../to` and
  `%/opt/fo` complete to directories and executable files. Relative
  paths are looked up in the `cd()` directory. Only the real
  filesystem is offered, since that's the only place a command can be
  run from, so namespace entries and non-executable files are left out.

## [0.15.0] - 2026-11-17

### Added

- `%cmd` can name the binary by path: `%./build/app`, `%../tools/gen`,
  `%/opt/foo/bin/foo`. A relative path runs from the directory set by
  `cd()`. A path that exists only in the namespace (such as
  `%/n/otherhost/bin/foo`) gives a clear error, since only the real
  filesystem can be run from. `fullscreen_programs` and
  `native_programs` match on the last part of the path, so
  `%/usr/bin/vim` still gets the whole screen.
- `%(expr)` accepts a `Path` as well as a `String`, so
  `%(/opt/foo/bin/foo)` works the same as `%/opt/foo/bin/foo`.

### Fixed

- A bare path after another argument in a `%cmd` call, as in
  `%grep "foo" /tmp/log`, is now read as a path. Before, it was read as
  division and the line failed to parse. Inside brackets, `/` still
  divides as usual: `%head (n / 2) /tmp/log`.
- A `%cmd` named by a relative path is now checked in the `cd()`
  directory it runs in, not in the directory 9sh was started from.

## [0.14.0] - 2026-11-15

### Added

- Long lines in the REPL now wrap onto the next row instead of being cut
  off at the right edge. Alt+Z toggles wrapping off and on. Wrapping is
  display only: toggling it or resizing the screen rewraps everything
  already shown, and copying (Ctrl+C, Alt+C) never adds a line break
  where a line wrapped.
- `exit()` and `quit()` (the same thing under two names). At the prompt
  they quit 9sh like Ctrl+D; in a script they end the script; in a file
  run by `source()` or a startup file they end just that file and the
  caller carries on; in a background `&` job they end the job. A script
  can set its exit status with `exit(3)` (0 to 255), or fail with a
  reason Plan 9 style with `exit("disk full")`, which prints the reason
  to stderr and exits with status 1; `exit("")` is success.
- `wrap(on)` turns wrapping on or off and `wrap()` reports whether it
  is on, for terminals or desktops where something else claims Alt+Z
  first.

## [0.13.0] - 2026-11-15

### Added

- REPL results are now syntax-highlighted with the same colors as typed
  input: numbers yellow, strings green, `true`/`false`/`null` magenta,
  paths blue, and in-stream errors red, including inside records and
  lists. A result that is a plain string, or a `%cmd`'s raw output, stays
  uncolored. The text and line breaks are unchanged; only colors are
  added.

## [0.12.0] - 2026-10-07

### Added

- The `?` help screen now copies like the prompt does: Ctrl+C copies the
  whole help text and Alt+C copies only what is currently visible. The
  keybinding list also now says paste is Ctrl+Shift+V and isn't available
  inside the help screen.

### Changed

- The namespace implementation moved into the `9p` module as
  `github.com/sandgorgon/9p/ns` (9p v0.10.0), so other 9P services can
  maintain and serve their own namespaces too. 9sh now imports it. The
  `/ns` introspection filesystem and the kyu text for `binds`/`bind_log`
  stay here, in the new `nsfs` package, which also provides
  `nsfs.New()` — a namespace with 9sh's identity (`9sh` as the owner of
  synthetic directories). The dialed-peer adapter (`remote/client_fs.go`)
  is replaced by the shared `ns.FromFid`. No behavior change; with
  9p v0.10.0, files cloned by a zero-name walk no longer share open state
  with the original.

## [0.11.1] - 2026-09-29

### Fixed

- Listing a bind point over a 9P2000.u connection failed with `p9: trailing
  bytes after message` (seen as `9vcs -C /nb status` under `-listen-unix`,
  where `/nb` was a bind). The namespace decoded each bound layer's
  directory listing as plain 9P2000 and re-encoded the merged result the
  same way, ignoring the version the client had negotiated; both now follow
  it. Plain 9P2000 clients are unaffected. Regression test:
  `TestBindPointListingHonorsNegotiatedVersion`.

## [0.11.0] - 2026-09-29

### Added

- `host_path(path)`: the real OS path behind a namespace `Path`, as a
  `String`. Works for `dir(...)` binds, `/local`, and path-binds of those
  (`bind /local, /work`); anything without an OS path (`dial()` remotes,
  `/jobs`, `/env`, synthetic directories, union binds) is an `ErrorVal`.
- [`examples/12_host_paths.ky`](examples/12_host_paths.ky): `host_path()`
  through a `dir()` bind and a path-bind, handed to a real `%cmd`.

## [0.10.1] - 2026-09-22

### Documentation

- Added [`examples/11_pty_jobs_and_attach.ky`](examples/11_pty_jobs_and_attach.ky):
  `&pty`/`attach()` had no runnable example, unlike every other feature
  area, despite the README pointing people at `examples/` to learn by
  running real programs. Scripts everything scriptable (creating a
  `&pty` job, `ctl resize`, writing to its `stdin`, reading its
  `stdout`) and documents the one line to try `attach()` with,
  interactively, in a comment — `attach()` itself blocks until you
  detach, so it can't be part of a script meant to run to completion.
- Restructured the language reference: the old "Quick start" section
  was actually 27 dense, unheaded bullets covering every feature —
  exactly what made `attach()` hard to find in the first place. Split
  into eight named, cross-linked sections (Namespace and binding, Jobs
  and processes, Pty jobs and remote terminals, Language basics, Data
  pipelines and collections, Environment/cwd/scripts, Remote hosts).
  Pure reorganization, no wording changes; also fixed one real
  pre-existing bug found along the way (a "see above" that actually
  pointed below).

## [0.10.0] - 2026-09-22

### Added

- Opt-in pty jobs: `ctl pty` before `ctl start` attaches a subprocess
  job to a real pseudo-terminal instead of plain pipes (merged
  stdout/stderr, `stdin` writes reaching a real line discipline — Ctrl-D
  for EOF, Ctrl-C/Ctrl-Z become real signals — process-group-wide
  `signal`/`kill`, and a working `ctl resize ROWS COLS` via
  `TIOCGWINSZ`, ROWS-then-COLS matching `stty size`'s own output order).
  A plain job's `resize` is unchanged. The server-side foundation for
  ssh-less remote terminals over 9P — see `attach(job)`, below.
- kyu syntax for the above: `%cmd args... &pty` backgrounds a
  subprocess job with a pty already opted into (`pty` written directly
  after `&`, no separator required), same shape as plain `&`. Rejected
  at eval time for anything that isn't a subprocess job (an
  in-process `&pty` has no OS process to attach a pty to). A `&pty`
  job's job-record `stdin` field is writable (`j.stdin = "text\n"`) —
  the first kyu syntax able to feed a backgrounded job's stdin at all.
  A plain job's `stdin` still pre-closes immediately as before.
- `attach(job)`: the ssh-less remote-terminal client this whole round
  was building toward. Takes over the terminal and streams bytes
  directly to/from a `&pty` job's real pty, local or `@host{}`-remote
  alike — Ctrl-D/Ctrl-C/Ctrl-Z reach the job like a real terminal,
  window size follows the local terminal's own, and Ctrl-] detaches
  back to the kyu prompt without touching the job (typed twice, sends a
  literal Ctrl-] through instead — telnet's own convention). Outside
  the interactive TUI (plain `-repl` or a script), this puts the local
  terminal in raw mode and streams bytes directly. Inside the
  interactive TUI, it instead takes over the whole screen with a real
  terminal-emulator widget (`widget.Terminal`, via `tui` v0.12.0's new
  `pty.Stream` seam) — the same screen-takeover a fullscreen `%cmd`
  (`vim`, `top`, ...) already uses. No 9mux changes were needed for
  this to work inside a 9mux pane: 9mux already hosts any command
  generically, `9sh` included, so a pane running `9sh` gets `attach()`'s
  screen takeover for free.

## [0.9.0] - 2026-09-22

### Added

- Ctrl+C now interrupts a foreground pure-kyu evaluation too — a
  `while true {}` typed directly at the prompt, or an unbounded
  self-recursive call, not just a foreground `%cmd` (which it already
  interrupted). Works in the TUI and in `-repl`. Ctrl+C's clipboard-copy
  binding in the TUI is otherwise unchanged — it's the conventional
  terminal split: interrupt while something's running, copy while idle.

## [0.8.0] - 2026-09-22

### Added

- `%(expr) arg1 arg2 ...` computes the external command's name at call
  time — the `%`-sigil counterpart to `@(expr)`. `expr` is evaluated to
  a `String` first, then behaves exactly like a literal `%name` from
  there: `fullscreen_programs`/`native_programs` checks, backgrounding,
  and job routing all see the resolved name. No computed-name form for
  a bareword `native_programs` call (no `%` sigil) — the parser has to
  know a bareword names a live native program to route it there at all.

## [0.7.0] - 2026-09-22

### Added

- `&` backgrounds any kyu expression now, not just `%cmd` — an
  in-process job (`status.kind` distinguishes it from a subprocess
  one) instead of a real OS process. A bare `{ ... }` block is
  auto-invoked with zero arguments; its result comes back as bytes on
  the job's `stdout` field, the same as a `%cmd`'s captured output.
  Local only: `@host{ ... }` still requires `%cmd` for anything
  backgrounded there. Killing one (`j.ctl = "kill"`) is cooperative —
  a running `while true {}` or self-recursive call stops at its next
  iteration/call, not instantly like a real signal; unbounded
  recursion is additionally depth-bounded on its own, so a missing
  base case fails cleanly instead of crashing the session. `stop`/
  `resume`/`signal`/`priority` remain subprocess-only ctl commands.

### Fixed

- The default TUI no longer freezes solid while a foreground `%cmd`
  runs: it stays responsive, and Ctrl+C now actually interrupts the
  running command (the same interrupt `9sh -repl`'s real Ctrl+C
  already used) instead of doing nothing until the command finished
  on its own. Ctrl+C at an idle prompt is unchanged (copies the
  transcript to the clipboard).

## [0.6.0] - 2026-09-20

### Added

- `@` takes its mount point as a `Path`-typed operand, like `bind`'s
  destination, so the target of a proxy job can be computed:
  `@/path { ... }` names any mount, and `@(expr) { ... }` takes any
  expression that evaluates to a `Path` — `@(/n + name) { %uptime }`, or
  over a list of hosts `hosts | each { |h| @(/n + h) { %uptime & } }`.
  Bare `@host { ... }` is unchanged and remains shorthand for
  `@/n/host` (it is always a literal name, never a variable lookup; use
  `@(expr)` for that). A path operand also reaches hosts whose names a
  bare identifier can't spell (`@/n/build-box`) and mounts outside `/n`;
  the local proxy linking record's `host` is then the mount path
  (`/mnt/ci`), while `/n/<host>` blocks still record the bare host name.
- `Path + String` appends a segment and yields a `Path` (`/n + name`),
  sharing one implementation with `join_path(base, name)`. The `Path`
  goes on the left — a `String` is never implicitly turned into a
  `Path`, and `"x" + /n` is an error that says so. `Path + Path` keeps
  meaning namespace union.

- `cp` and `mv` treat an existing directory destination as "into it", as
  their Unix namesakes do: `cp(/f, /d)` writes `/d/f`, `mv(/a/f, /d)`
  moves it there, and `cp(/a, /d)` / `mv(/a, /d)` on a directory land at
  `/d/a`. This replaces the "copying/moving into a directory not yet
  supported" errors. Still no merge: a destination that already has an
  entry of that name is refused with nothing touched.

### Changed

- The error for an `@` whose mount isn't bound now names the mount and
  suggests `bind dial("addr"), /n/host` with a `Path` literal (it used
  to show a quoted string, which `bind` rejects).

- Bumped `github.com/sandgorgon/tui` from v0.9.0 to v0.11.0: v0.10.0
  reports a `RawKeyClaimer`'s release key to `Update` as
  `tui.ReleaseMsg`, and v0.11.0 adds the optional `FocusRequester`
  interface for moving focus synchronously. No API change 9sh uses; no
  behavior change here.

- Documented `reset_config()`'s one limitation where users can see it (the
  language reference and help screen, and the README), it having lived
  only in a Go comment: a layer a dotfile binds onto one of the six
  protected roots survives a reset, and how to avoid that. The reference
  and help screen also listed five protected roots; the sixth is `/ns`.

- `ctl resize` on a job now says why it can't work — jobs run over pipes,
  not a pty, so there is no terminal to resize — instead of promising
  "pty/tui integration is a later phase". It stays a recognized command
  so the answer is that message rather than "unknown command". The job
  `ctl` vocabulary (`start`, `stop`, `resume`, `kill`, `signal`,
  `priority`, `detach`) is now written down in the README, where before
  only `stop` and `kill` appeared.

### Fixed

- `cp` and `mv` refuse to copy or move a directory into itself
  (`cp(/a, /a/new)` used to recurse until the path grew too long, taking
  tens of seconds), and — now that a directory destination is resolved —
  refuse `mv(/d/f, /d)`, which would otherwise copy the file onto itself
  and then delete the only copy. The check is on namespace paths, so a
  bind that aliases the source elsewhere isn't seen through.

### Removed

- The `F1` help binding in the interactive TUI. `?` at an empty prompt
  is now the only way to open the help screen: terminal emulators keep
  function keys for themselves (xfce4-terminal never forwards `F1`), so
  9sh binds none.

## [0.5.1] - 2026-09-20

### Added

- `dev` on every file reached through a bound filesystem: the id of the
  layer serving it, as Plan 9's `Dir.dev` names the mounted server. It
  is a field of `ls`/`stat` records, `which_bind()` and `binds()` (and
  `/ns/binds.json`), so an entry in a merged union listing can be tied
  back to its layer — `binds() | where { |b| b.dev == e.dev }` — without
  a `which_bind` per entry. It is stamped in `Stat.Dev` inside the
  namespace, on a stat and on directory reads at any depth (patched in
  place in the raw entries, so offsets and 9P2000.u entries are
  unaffected). Following Plan 9: binding an existing path (`bind /src,
  /alias`) doesn't change which server a file lives on, so the alias
  keeps the source layer's id and its own `binds()` row reports 0; the
  ids are this namespace's own, so `-listen`/`-listen-unix` send `dev`
  as zero (`ns.Unstamped`) and a dialing peer stamps its own; synthetic
  directories have `dev` 0; ids are never reused after `unbind`.
  `examples/09` demonstrates it.

### Changed

- Listing a bind point whose every layer fails now returns an error
  instead of an empty directory, so an unreachable bind (a dropped
  remote, a server-side failure) is no longer indistinguishable from an
  empty one. The error names each failed layer by its bind spec, e.g.
  `dial("host:1"): read: connection reset`. A dead layer in a union
  still doesn't hide the healthy ones, and a bind point with explicit
  child nodes still lists them. `mv` of a directory out of an
  unreachable bind now fails before creating its destination (it used to
  leave an empty one behind); `rmdir` and `mv` never removed the source.

### Fixed

- Listing a directory of a dialed server bound into the namespace
  returned an empty list instead of its entries: `ls("/i/9ed/*")` on a
  bound 9ed Unix socket gave `[]`. Namespace listings read a directory
  without opening it, which the in-process filesystems accept but a
  remote fid does not (`remote: read: not open`), and the failed layer
  was then skipped silently. A remote directory is now opened read-only
  on its first read.

## [0.5.0] - 2026-09-20

### Added

- `examples/09_namespace_introspection_and_safety.ky` and
  `examples/10_regex_and_collections.ky` — runnable, verified examples
  for the 0.4.30 features (`write`/`append`, read-only binds, `binds()`,
  `which_bind()`, `bind_log()`, `in_ns`, `source()`, regex, `range`,
  `zip`, `keys`/`values`). The example count in the READMEs is updated.
- `?` at an empty prompt opens the help screen, as a second way in for
  terminals that keep `F1` for themselves (xfce4-terminal binds it to
  its own Help menu and never forwards it). It only claims the key at a
  truly empty prompt — after any text, or inside an open multi-line
  block, `?` still types a `?`, so the postfix error-check operator
  (`f()?`) is unaffected. `F1` works as before; the help screen already
  closed on `?`.

## [0.4.30] - 2026-09-20

### Added

- `binds()` namespace builtin and a read-only `/ns` filesystem
  (`/ns/binds`, `/ns/binds.json`) that report every layer bound in the
  namespace — destination, source expression (`/local`, `dial("h:1")`,
  `dir("/x")`), and canonical disposition. `/ns/binds` is replayable
  kyu (bootstrap binds with no kyu spelling appear as comments);
  `binds()` is the `Table`-of-`Record`s view, like `ps()` over `/jobs`.
  Previously nothing recorded a bind's parameters after it ran.
- Bind history is persisted: with session history available, every bind
  and unbind is appended to `~/.config/9/session/binds/<day>.nrl` (and
  checkpointed into 9vcs with the job history), so it survives the shell
  and is browsable at `/session/binds/`. Startup-config binds are
  included; bootstrap binds and `in_ns` blocks are not. New
  `session.ReadBinds` and `ns.Namespace.OnBind` (the hook that feeds it).
- `in_ns { ... }` — runs a block against a private copy of the namespace
  (`ns.Namespace.Clone`); binds and unbinds inside don't leak out, and
  the original is restored on any exit, including an error or `break`.
  `/ns/binds` and `/ns/log` inside describe the copy. `checkout` now
  reads the current namespace instead of the one captured at startup,
  so it follows the swap.
- `-listen-root PATH` and `-listen-ro` flags — narrow what the `-listen`
  (network) listener serves: only `PATH`, as the peer's `/` (with `..`
  unable to climb out of it), and/or read-only. Previously an
  authorized peer saw the whole namespace, `/env` included.
  `-listen-unix` is unchanged, since local jobs rely on it reaching
  everything. Backed by a new `ns.Namespace.Subtree`.
- `bind SRC, DST[, disposition][, ro]` — the `ro` flag makes a bind
  read-only: writes, creates, removes and renames through it fail, while
  the same tree bound elsewhere (or reached by its original path) stays
  writable. Reported as a `ro` field by `binds()`/`bind_log()`/
  `which_bind()` and preserved in `/ns/binds` and `/ns/log`.
- `match`/`capture`/`replace_re` regex builtins (Go RE2), `range`,
  `zip`, and `keys`/`values` for records.
- `write(path, str)` / `append(path, str)` namespace builtins — write a
  string to a namespace file (creating it if needed), the counterpart to
  `cat`.
- `bind_log()` builtin and `/ns/log`, `/ns/log.json` — an append-only
  history of every successful bind and unbind with its original
  disposition and time (`binds()` reports canonical dispositions and
  drops unbound paths). `/ns/log` is replayable kyu. Capped at the
  newest 1000 entries.
- `which_bind(path)` builtin (and `ns.Namespace.Resolve`) — reports the
  bind point, union layer and in-layer path that serve a given path,
  mirroring what a real walk would do. Local namespace only.
- `binds(path)` — the same list filtered to layers bound at `path` or
  beneath it, by whole path segments.
- `source(path)` builtin — runs a kyu file from the namespace against
  the session, so `source(/ns/binds)` replays a namespace. Parse errors
  are an `ErrorVal` (nothing runs); self-sourcing is bounded at 32 deep.
- `/ns` joins `/jobs`/`/local`/`/env`/`/config`/`/session` as a
  bootstrap root `reset_config()` leaves in place.

### Fixed

- `config.ky` is now parsed with the same native-program lookup as
  dotfiles and `source()`, so a native program bareword behaves the same
  in every file the shell loads.
- `mv(dir, existing_dir)` within one parent directory silently replaced
  an *empty* destination directory (the underlying `rename(2)` allows
  it) instead of refusing, unlike the cross-directory form. It now
  returns the same "already exists" `ErrorVal` in both cases.

## [0.4.29] - 2026-09-15

### Added

- `mkdir(path)` namespace builtin — creates `path`, creating any
  missing intermediate directories along the way (`mkdir -p`
  semantics); a no-op if `path` already exists as a directory.
- `rmdir(path)`/`rmdir(path, recursive)` namespace builtins — remove an
  empty namespace directory, or, with `recursive` true, a directory and
  everything beneath it.
- `cp(src, dst)` now allows a directory `src`: `dst` is created fresh
  as a full recursive copy of the tree (`dst` must not already exist).
- `mv(src, dst)` now allows a directory `src` for a same-parent rename
  (a metadata-only `WStat`, same as a file) and for a cross-directory
  move (a recursive copy via the same primitive `cp`'s directory mode
  uses, followed by a recursive remove of `src`).
- `source_config()`/`reset_config()` — re-run `config.ky`/`common.ky`/
  `hosts/<hostname>.ky` at runtime, the same sequence 9sh's own
  bootstrap runs once at startup. `source_config()` is additive (a
  plain `bind`/`:=` already overwrites its own target); `reset_config()`
  first clears user variables and non-core namespace binds so a removed
  dotfile line actually goes away.
- `history()`/`history_delete(index)`/`history_clear()` — list, remove
  one entry from, or wipe the TUI's REPL recall history (Up/Down,
  Ctrl+R) from kyu itself; TUI-only.
- `history_mode := "unique"` (default `"all"`, seeded in a fresh
  `config.ky`) — when set, submitting a line removes any earlier
  occurrence of an identical one first, so history never holds two
  copies of the same command.
- `get_field(name, record)` — reads a record field by a runtime String
  name, the dynamic counterpart to `.field`'s literal-identifier-only
  syntax. Pipeable (`record | get_field("name")`); composes with `each`
  for "a list of property names, give me a list of values":
  `["a", "b"] | each { |p| get_field(p, record) }`.

### Fixed

- `ns.nsFile.Remove`'s error message on an unbound namespace bind point
  said "no unbind yet" — stale since `unbind DST` shipped; now points
  at it.
- The TUI's transcript and input history were silently wiped every time
  a fullscreen program (`vim`, `9ed`, ...) exited. `Model.View` built
  the kyu-repl widget fresh from `&kyuReplWidget{}` on every call; the
  reconciler discards a Component's retained widget the moment its Node
  is absent from a whole frame, which is exactly what happens for as
  long as a fullscreen attachment owns the screen — so control coming
  back minted a brand-new, empty widget. `Model` now owns the one
  long-lived `kyuReplWidget` instance itself.

### Changed

- Bumped `tui` to v0.9.0 (from v0.8.0) — v0.8.1's `Theme.Info`/`Accent`
  color-collision fix and v0.9.0's `TextArea`/`TextInput`
  `OnSelectionChange` callback; no breaking API changes, nothing in
  9sh's own use of the library affected.

## [0.4.28] - 2026-09-11

### Fixed

- `kyu/parser`'s `parseGroupedExpr` mis-parsed a parenthesized
  expression whose content itself ended in a `Call` or a nested
  group — `(5 | format("{}"))`, `(vars())`, `((1))` all failed with
  "unexpected token )", while the unparenthesized form parsed fine.
  Cause: `)` closes both a `Call`'s own argument list and a grouped
  expression, and the helper used here accepted `cur` as the group's
  closer whenever it already equaled `RPAREN` — true for the *inner*
  Call's closing paren, which it isn't the same token as. Found while
  writing `examples/`'s data-pipeline script. Fixed by always
  requiring `peek` to be the group's own `)` here, never accepting
  `cur` — the ambiguity is specific to this one call site, since
  every other `expectPeekOrCur(...)` use closes a construct
  (`if`/`while` blocks, record literals) whose closing token can't
  also belong to an unrelated inner production the way `)` can.

## [0.4.27] - 2026-09-11

### Added

- Docs: a "Startup sequence" section in README.md spelling out
  `bootstrap`'s exact order (namespace binds, `-listen`/`-listen-unix`,
  then `config.ky`, then `common.ky`/`hosts/<hostname>.ky`) and the
  nuances that fall out of it — `config.ky` loading before dotfiles so
  a dotfile can extend `fullscreen_programs`/`native_programs` instead
  of redeclaring them, the host file overriding `common.ky` because it
  loads second, and which of the three separate `~/.config/9`
  subdirectories are auto-seeded vs. auto-managed vs. never
  auto-created. Previously only documented as Go doc comments on
  `cmd/9sh`'s `bootstrap`, `config.Load`, and `dotfiles.Load`. Mirrored
  as a fourth in-app `?`/F1 help-screen section (`replui/help.go`,
  `startupSequenceHelp`), jumpable with `4` alongside the existing
  `1`/`2`/`3` sections.
- Docs: an `examples/` directory with eight small, runnable `.ky`
  scripts, one feature area each (namespace basics, jobs, data
  pipelines, strings/formatting, control flow/closures, env vars vs.
  kyu variables, remote/local namespaces, script args + file ops) —
  each verified against the real built binary, not just written
  prose. Previously every example anywhere in the docs was an inline
  prose fragment; nothing a newcomer could actually run end to end.
  Pointed to from README's Quick Start.

## [0.4.26] - 2026-09-10

### Changed

- Bumped `github.com/sandgorgon/tui` from v0.6.2 to v0.8.0. The
  fullscreen `%cmd` handoff (`vim`, `top`, `ssh`, ... — see
  `fullscreen_programs`) now supports scrollback via mouse wheel and
  `PageUp`/`PageDown` (up to 10,000 lines) — the same `widget.Terminal`
  9mux's own Terminal pane uses — while leaving alt-screen programs
  (`vim`, `htop`, `less`, ...) alone since they manage their own
  scrolling. Wired the app's theme through so the "[scrollback N/M]"
  indicator matches the rest of the UI instead of rendering unstyled.
  v0.6.2 to v0.7.0 in between was theme-only (a new `Chrome`/
  `ChromeText` pair backing the scrollback indicator's styling; no
  9sh-visible effect on its own).

## [0.4.25] - 2026-09-09

### Added

- `9vcs` added to the default `native_programs` list, alongside `9ed`.
  `9vcs` v0.1.7 added a `-C <path>` flag that, under a 9sh session
  (`$_9SH_UNIX_SOCK` set), resolves against 9sh's own namespace first
  — the same self-resolving pattern `9ed` already uses — so it
  qualifies for the same literal-`Path`-passthrough treatment instead
  of `%cmd`'s ordinary checkout guard. `9vcs` is an ordinary CLI, not
  a terminal-owning program, so it's added only to `native_programs`,
  not `fullscreen_programs`.

### Changed

- Bumped `github.com/sandgorgon/9p` from v0.7.1 to v0.9.1 — no API
  breakage, both intervening releases are additive/opt-in
  (`client.File.Rename`/`Remove`; optional 9P2000.u symlink support
  via `client.WithUnixExtensions()`, negotiated only when both sides
  ask for it). Worth taking regardless of the additions: v0.8.0 also
  fixed a real path-confinement gap in `examples/dirfs` — a symlink
  planted at an intermediate path component could escape the exported
  root at syscall time — and 9sh's own `/local`/`/env`/`/config`/
  `/session` namespace binds go through that exact `dirfs` backend
  (`cmd/9sh/main.go`, `kyu/eval/builtins.go`).
- `sandgorgon/tui` checked against upstream — already at the latest
  tag (`v0.6.2`, matching go.mod); no bump needed.
- `native_programs`' namespace-only `Path` handling no longer checks
  out/materializes to a scratch copy — a `Path` argument is now passed
  through as its literal path text, untouched. This follows `9ed`
  v0.8.0 dropping `$_9SH_NS_PATH` in favor of resolving namespace paths
  itself (dialing `$_9SH_UNIX_SOCK`, trying an absolute argument as a
  literal namespace `Walk` first or a relative one rooted at `/local`,
  falling back to a real OS path only if the namespace doesn't claim
  it): the checkout round-trip 9sh did on `9ed`'s behalf was not only
  redundant but reintroduced the read/write staleness window
  `native_programs` was meant to avoid. `fullscreen_programs`'
  checkout-and-write-back treatment (`vim`, ...) is unchanged.

## [0.4.24] - 2026-09-08

### Added

- `rm(path)`/`mv(src, dst)` namespace builtins — `server.File.Remove`/
  `WStat`, already implemented by every backend a namespace can bind,
  now exposed to kyu directly. `mv` does a real in-place rename via
  `WStat` when `src`/`dst` share a parent directory, falling back to
  copy-then-remove otherwise. Both regular-file only, no recursive
  directory support yet, same v1 scope as `cp`.
- `format_time(layout, epoch_seconds)`/`humanize_time(epoch_seconds)`
  give `stat`/`ls`'s raw Unix-epoch `mtime`/`atime` fields a
  human-readable rendering (a fixed Go reference-time layout, or a
  short relative phrase like `"5 minutes ago"`).
- Ctrl+L clears the interactive TUI's transcript (bash/zsh/readline
  convention) — history (Up/Down, Ctrl-R) is untouched.
- A third call-name tier alongside kyu builtins and `%cmd`: a new
  `native_programs` kyu variable (mirrors `fullscreen_programs`,
  defaulted in `/config/config.ky`) names external programs that are
  themselves namespace-aware — `9ed` is the first, seeded by default.
  Listed names are callable bareword, no `%` sigil needed (including
  Plan-9-style digit-leading names like `9ed`), and a namespace-only
  `Path` argument gets the same transparent checkout-and-write-back
  treatment `fullscreen_programs` already gets, instead of `%cmd`'s
  ordinary error. Composes into pipes and closures exactly like `%cmd`
  does, since it produces the identical AST node under the hood.

### Fixed

- A foreground `%cmd`'s captured stderr was written straight to the
  real `os.Stderr` unconditionally, corrupting the interactive TUI's
  own screen (it owns the terminal via a diffed renderer; a raw write
  outside that renderer's bookkeeping desyncs "what's on screen" from
  reality). Now routed through the same transcript ordinary results
  already go through, whenever the TUI is running.
- `list + list` had no case in kyu's `+` operator at all, despite
  `fullscreen_programs`' own docs already describing `x := x + [...]`
  as the way to extend a config-driven list variable — nobody had
  exercised it until `native_programs` needed the identical pattern.

### Changed

- Bumped the `tui` dependency to v0.6.2: retunes `DefaultDark`/
  `DefaultLight`'s `Border`/`Muted` contrast and `Success`/`Warning`/
  `Error` colorblind-safety/ANSI-16 fallback — the exact theme the
  help overlay renders with.

## [0.4.23] - 2026-09-07

### Added

- `%cmd` now detects fullscreen programs (`vim`, `top`, `htop`, `less`,
  `man`, `ssh`, `nano`, `mutt`, `emacs`, `vi`, `nvim` by default) via a
  new `fullscreen_programs` kyu variable, and hands them the real
  screen and keyboard directly — including inside the interactive TUI,
  via the same real-pty machinery a hosted shell already used. A
  namespace-only `Path` argument to a fullscreen command is
  transparently materialized via `checkout()` and written back on
  exit, instead of erroring the way an ordinary `%cmd` does.
- New `/config` namespace path, backed by `~/.config/9/config/config.ky`
  (auto-created with sensible defaults on first run) — settings like
  `fullscreen_programs` are now real, namespace-visible, checkout-able
  files instead of hidden Go-side state, loaded before `common.ky`/
  `hosts/<hostname>.ky` so dotfiles can extend them.
- New `/session` namespace path, backed by the same directory session
  history is already recorded to (`~/.config/9/session`) — the day-
  sharded `.nrl` history files are now real, namespace-visible,
  checkout-able files, reachable the same way `/jobs`/`/local` already
  are (including from an external tool like `9mux`'s 9P-browsing pane
  over `-listen-unix`, with no bespoke session-viewer needed on that
  side). Bound unconditionally whenever a home directory exists, even
  without `9vcs` on `PATH` — reading past history back is plain disk
  I/O — so a 9vcs-less run still gets a (possibly empty) `/session`,
  just without new entries being recorded into it.

### Changed

- **Breaking:** the multi-pane multiplexer (package `pane` — split/
  resize/minimize/zoom, the control strip, and the namespace-browser/
  job-viewer/session-viewer panes) is gone from this binary. Its
  generic mechanics moved to a new, separate project,
  [`9mux`](https://github.com/sandgorgon/9mux) (any command in a pane,
  9sh included), which as of its own `v0.1.0` also ships a native 9P-
  browsing pane — pointed at a running 9sh's `-listen-unix` socket, it
  reproduces the removed browser/job-viewer panes' own capability (a
  live directory listing; a job table with live wait-driven auto-
  refresh and a kill keybinding) without 9mux depending on 9sh as a Go
  library — see that repo's README for the browsing-preset config
  syntax. 9sh itself now ships a single-screen interactive TUI instead
  (new package `replui`) — the same kyu REPL
  editing experience (live syntax highlighting, Ctrl-R history search,
  Tab completion, the fullscreen-`%cmd` handoff above) with no split
  tree around it. Run `9sh` with no arguments for this screen exactly
  as before; run it inside a `9mux` pane for a multi-pane terminal. New
  keybindings replace what the removed control strip's buttons did:
  `F1` toggles the built-in help screen (was the `help` button), and
  Ctrl+D at an empty prompt quits (was the `quit` button) — the
  `theme` button has no replacement, since nothing left on this single
  screen is theme-colored chrome to toggle.

### Removed

- **Breaking:** the `$cmd` sigil/syntax (`ast.PassthroughStmt`) is
  gone. It existed to give a command the real terminal directly, but
  only worked outside the TUI; `%cmd`'s new fullscreen detection
  supersedes it everywhere, including inside the TUI, which `$cmd`
  never could reach. `$` is now an illegal lexer token — replace any
  `$cmd arg...` with a plain `%cmd arg...` (add the command name to
  `fullscreen_programs` if it isn't already covered by the default
  list).

## [0.4.22] - 2026-09-07

### Fixed

- Bumped `github.com/sandgorgon/tui` to v0.6.0 and set `Frameless` on
  the job-viewer, session-viewer, and namespace-browser panes' `List`
  widgets — each was drawing its own border one cell inside the
  pane's own frame, a redundant double border that also wasted two
  rows and two columns of content space.

## [0.4.21] - 2026-09-07

### Fixed

- Bumped `github.com/sandgorgon/tui` to v0.5.2. Clicking the control
  strip's `help` button opened and then immediately closed the `?`
  screen again on the same click's release event
  ([sandgorgon/tui#28](https://github.com/sandgorgon/tui/issues/28)).
  Exiting 9sh while focus was on a widget that hides its own caret
  (e.g. a button, a `List`) also left the real terminal cursor hidden
  after exit ([sandgorgon/tui#29](https://github.com/sandgorgon/tui/issues/29)).

## [0.4.20] - 2026-09-07

### Added

- `find(dir, pattern)`, `cat(path)`, `cp(src, dst)`, and `ps()`
  builtins — recursive namespace search (`glob`'s missing `**`), a
  namespace file's content read and copied without a full
  `checkout()` round trip, and a structured `Table` view of `/jobs`
  instead of hand-walking its `status` files.
- The namespace-browser pane now previews a selected file's content in
  place (`Enter`/click a file; `Esc`/`Backspace` returns to the
  listing) instead of doing nothing — the browse pane's answer to
  `cat(path)`.

### Fixed

- A pane title bar's `(x/d/r/z/+/-)` hint now sits directly beside its
  title words instead of past the `[zoomed]`/`(exited)` badges at the
  very end of the label.

## [0.4.19] - 2026-09-07

### Fixed

- Bumped `github.com/sandgorgon/tui` to v0.5.1, fixing
  [sandgorgon/tui#26](https://github.com/sandgorgon/tui/issues/26) —
  a shell pane's `Terminal` was forwarding every mouse click to the
  hosted shell unconditionally, so a plain shell with no mouse
  reporting enabled received the raw SGR mouse bytes as literal
  keyboard input (visible as garbage like `0;37;9M3;37;9m` typed into
  the prompt on click). Also picks up correct SS3 arrow/Home/End key
  encoding under DECCKM application cursor-key mode, relevant to
  full-screen programs (vim, less, ...) run inside a shell pane.

## [0.4.18] - 2026-09-07

### Fixed

- A focused pane's title bar no longer fills its entire width with the
  focus highlight — the highlight now stops right after the label text
  (e.g. the closing `)` in `(x/d/r/z/+/-)`), with the rest of the row
  falling back to the plain border color, so a focused title reads as
  a highlighted label rather than one solid-colored block. Control-strip
  buttons are unaffected.

## [0.4.17] - 2026-09-06

### Added

- `round(places, number)` builtin — rounds to a fixed number of decimal
  digits, half-away-from-zero, always returning a Float. Fills the gap
  `format`'s `"{}"` doesn't cover (shortest round-trip formatting, no
  precision control): `number | round(2) | format("{}")` for a String
  with a guaranteed decimal precision.

## [0.4.16] - 2026-09-06

### Added

- `len`/`repeat`/`pad_left`/`pad_right` builtins — `len` counts runes
  for a String or elements for a List/Table; `repeat`/`pad_left`/
  `pad_right` are for building an exact fixed-width line of output
  (aligned columns, a separator rule) without hand-writing a
  self-recursive closure for something this ordinary.
- `upper`/`lower`/`starts_with`/`ends_with`/`index_of` string builtins,
  and `contains`/`index_of` now also accept a `List`/`Table` input
  (element equality) instead of only a String substring check.
- `to_int`/`to_float` builtins — parse a String into a number (an
  unparseable one is an `ErrorVal`, not a hard error); previously there
  was no way to do arithmetic on a script's own `args`, which always
  arrive as `String`.

### Fixed

- `kyu/eval/docs.go`'s documented signatures for `split`/`replace`/
  `contains` had the string argument first (`split(str, sep)`); the
  real, tested argument order puts it last (`split(sep, str)`), matching
  every other builtin's "explicit args..., then the pipeable input"
  convention. Docs corrected to match actual behavior.

## [0.4.15] - 2026-09-06

### Fixed

- `pane/kyurepl.go`'s `resultLines` only split embedded `\n` characters
  into separate transcript rows for `%cmd` output (`value.Bytes`) —
  every other result kind, including a plain kyu `String` (e.g. from
  `... | join("\n")`), was handed to a single transcript row as-is.
  Since a row painter has no notion of a line break mid-row, each
  embedded newline rendered as a blank/space instead of an actual line
  break — two consecutive newlines (a template's own `\n` plus
  `join("\n")`'s separator) showed up as two spaces. `resultLines` now
  splits on `\n` for any result kind, not just `Bytes`.

## [0.4.14] - 2026-09-06

### Fixed

- `kyu/eval/docs.go`'s `Signature` field for `where`/`select`/`sort_by`/
  `group_by`/`each`/`any`/`all`/`take`/`skip`/`last` showed bareword
  pseudo-syntax (e.g. `... | select field1, field2, ...`) that doesn't
  actually parse — these are plain functions, not keywords, so the real
  syntax needs call-parens and, for predicates, the `{ |row| ... }`
  pipe-position closure sugar (e.g. `... | select("field1", "field2")`,
  `... | where { |row| cond }`). This table is the source for both
  `help(name)` and the in-app `?` screen's language-reference section,
  so the wrong syntax was reaching users directly. Also fixed the same
  bug in README.md's own `vars() | where kind == "path"` example.

### Added

- `last` now accepts an optional count (`... | last(n)`, the last n
  elements as a List), matching what its doc description already
  claimed and mirroring `take`/`skip`'s existing count-argument
  handling — previously `last` rejected any argument at all.

## [0.4.13] - 2026-09-06

### Fixed

- v0.4.12's Tab-completion change updated README.md and `docs.go` (the
  `help(name)`/`?`-screen-section-2 source) but missed `pane/help.go`'s
  `keybindingHelp` — a separate, hand-maintained block behind the
  in-app `?` screen's section 1, describing the old (identifiers/
  external commands only) Tab behavior. Also added a bullet to the
  README's "Coming from bash/zsh" section (and its `?`-screen
  condensation, `bashZshHelp`) covering the new `%cmd`/`$cmd`
  namespace-path guard directly, since that section is exactly where a
  user would otherwise make the mistake it catches.

## [0.4.12] - 2026-09-05

### Fixed

- A bare `Path` right after a `%cmd`/`$cmd` command name (`%cat
  /etc/hosts`) mis-lexed as division (`cat / etc / hosts`) instead of
  a Path literal — the same disambiguation gap already known and
  worked around for `bind`'s SRC/DST, never previously hit for
  external calls. Only the first argument right after the command
  name is covered; a bareword Path after a non-Path argument (`%grep
  "foo" /path`) still divides, a known, narrower remaining gap.

### Added

- `%cmd`/`$cmd` now guard against a namespace-only `Path` argument
  (e.g. `%cat /local/foo`, where `/local` has no real OS path):
  previously it reached the external binary as a meaningless literal
  string, either a confusing `ENOENT` from inside the binary's own
  process or, worse, an unrelated real file at the same string. Now
  it errors with a clear hint to use `checkout` instead — unless the
  path resolves to a real filesystem path too, or doesn't resolve in
  the namespace at all (an ordinary typo still gets the external
  tool's own honest error).
- Tab completion inside a bare `Path` literal now offers entries from
  both the real filesystem and the attached namespace, merged —
  previously only external-command-name completion (right after a
  `%`/`$` sigil) existed; a `Path` fragment completed to nothing at
  all. Directories (real or namespace) get a trailing `/`, matching
  classic shell completion.

## [0.4.11] - 2026-09-04

### Added

- `help(name)`/`help()` builtin: returns a builtin/keyword's signature
  and description as a `Record` (or every entry as a `Table` with no
  argument), read from a single hand-maintained table shared with the
  pane multiplexer's `?` screen.
- The `?` help screen now has three sections instead of just
  keybindings: the original keybinding reference, a full kyu language
  reference (generated from the same table `help()` reads, so the two
  can't drift apart), and a plain-text condensation of the README's
  "Coming from bash/zsh" mental-model section. `1`/`2`/`3` jump
  straight to a section.

## [0.4.10] - 2026-09-04

### Added

- `path(str)` builtin: explicit `String` -> `Path` conversion, so
  dynamically-built path text (`format(...)`, `split`/`join`,
  `getenv(...)`) can reach `bind`/`checkout`/`stat`/`join_path`'s base
  — all of which require an actual `Path` and reject a `String`, same
  as `dial`/`dir` require a `String` and reject a `Path` in the
  opposite direction. Requires an absolute string, same rule `dir()`
  already applies.

## [0.4.9] - 2026-09-04

### Added

- `stat(path)`/`ls(pattern)` builtins: real namespace file metadata
  (size, permissions, `is_dir`, mtime/atime, uid/gid), which was
  always one `Stat(ctx)` call away in the underlying 9P layer but never
  surfaced to kyu. `stat` returns one `Path`'s properties as a
  `Record`; `ls(pattern)` is `glob`'s metadata-bearing sibling — same
  directory-and-pattern matching, returning a `Table` instead of bare
  `Path`s.

### Fixed

- Docs: several README examples showed `%ls <namespace-path>` (e.g.
  the Quick Start's own first example) as if it worked — it doesn't
  and can't: `%cmd` hands a `Path` argument to the real external binary
  as a literal string, with no namespace resolution. Replaced with
  `ls`/`glob`, the actual working namespace-native mechanisms.

## [0.4.8] - 2026-09-04

### Fixed

- Pane multiplexer: a pane's title bar now stays highlighted while
  focus is on any of that pane's own widgets (its content included),
  not only while the title bar itself is the literal tab-focused
  widget — previously tabbing from a pane's title onto its own content
  made the highlight disappear even though you were still working in
  that pane, including the very first pane at launch, whose title bar
  showed unfocused despite already having real keyboard input. Bumps
  `tui` v0.1.13 → v0.5.0 for the new `tui.FocusAware` hook
  (`sandgorgon/tui#24`).

## [0.4.7] - 2026-09-03

### Added

- `dir(path)` builtin: wraps an arbitrary absolute host directory into
  a bindable value, `dial(addr)`'s local sibling — `bind` could
  previously only reach the real filesystem through `/local`'s own
  startup bind, nothing else.
- `join_path(base, ...segments)` builtin: builds a `Path` from an
  already-fully-qualified base plus string segments, without
  introducing any notion of a namespace-relative cwd (kyu deliberately
  has none — see the new README section below).
- `vars()` builtin: lists your own `:=`-defined kyu variables as a
  pipeable `Table` (name/kind/value), filtered clear of builtins.
  `unset(name)` is its companion removal verb.
- README: new "Coming from bash/zsh: there is no current directory"
  section, explaining why kyu's namespace has no cwd concept and what
  `/local`/`cd()`/`pwd()` actually are — a persistent point of
  confusion for anyone arriving from a Unix shell.

## [0.4.6] - 2026-09-03

### Fixed

- Docs: the README's kyu-repl Tab row only described identifier
  completion, missing the `%`/`$`-sigil PATH-command behavior added in
  0.4.5. The in-app help screen (opened with `?`) was also missing Tab
  completion, Ctrl+R reverse history search, and Ctrl+\ release-focus
  for the kyu-repl pane entirely — a pre-existing gap from when those
  first shipped, not something 0.4.5 introduced.

## [0.4.5] - 2026-09-03

### Added

- Kyu-repl pane: Tab now completes external command names against real
  `PATH` executables right after a `%`/`$` sigil, instead of only
  offering user variables/builtins/keywords in that position. Resolved
  through the same `/env`-backed `PATH` a `%cmd`/`$cmd` would actually
  use, so completion never offers a name the command wouldn't resolve
  to; the fragment scan allows internal hyphens (`docker-compose`,
  `apt-get`), matching how the lexer itself reads an external command
  name.

## [0.4.4] - 2026-09-03

### Fixed

- Pane multiplexer: a shell pane's output now appears right after
  pressing Enter, instead of needing one more unrelated keypress to
  force a redraw. `widget.Terminal`'s pty output updates its internal
  screen state in a background goroutine, but that only became visible
  the next time the app happened to render a frame for some other
  reason — nothing was driving a periodic redraw while a shell pane
  was live.

## [0.4.3] - 2026-09-03

### Fixed

- `cd(path)`: a relative `path` is now resolved against the current
  virtual cwd (falling back to the real `os.Getwd()` before `cd()` has
  ever been called), instead of being checked against — and, on
  success, stored as — the real OS process's own unrelated working
  directory. Previously `cd("/a")` followed by `cd("b")` landed `pwd()`
  on the literal string `"b"` instead of `/a/b`.

## [0.4.2] - 2026-09-03

### Added

- `pwd()` builtin: reads the working directory `cd()` set directly from
  in-process state (`Env.Cwd()`), instead of needing to shell out to
  `%pwd`. Falls back to the real `os.Getwd()` before `cd()` has ever
  been called, so it's truthful from startup.

## [0.4.1] - 2026-09-02

### Fixed

- Lexer: a command name right after `%`/`$` that starts with a digit
  (e.g. `9ed`, `9term` — Plan-9-style tool names) is now recognized as
  the external-call sigil form instead of falling through to the `%`
  modulo operator, which produced `unexpected token %("%")` at
  statement start.

## [0.4.0] - 2026-09-01

### Added

- New `$cmd` syntax: runs an external command connected directly to the
  real terminal's stdin/stdout/stderr, with no job created and no output
  capture — for programs `%cmd` structurally can't support because it's
  always job-tracked (a job's streams are in-memory buffers, never a
  real TTY), like `vim`, `ssh`, or another interactive REPL. A dedicated
  statement (not an expression), so it can't appear inside a pipe or as
  a call argument. Available in the plain REPL (`-repl`) and scripts;
  refused with a clear error inside the pane multiplexer's kyu REPL
  pane, where it would race the TUI's own raw-mode stdin reader for
  every keystroke — use a shell pane (`+ shell`) there instead.
- kyu gains a loop construct: `while cond { body }`, plus `break` and
  `continue`. Previously the only way to iterate was recursion via a
  self-referencing closure. A nested loop's `break`/`continue` only
  affects its own innermost `while`.
- `cd(path)` sets the working directory `%cmd`/`$cmd` subprocesses run
  in. Per-session state (the same shape as `bind`/the namespace itself),
  not a real `os.Chdir()` — every pane in a TUI session shares one
  process, so a real chdir would silently redirect every pane at once.
  Propagates to job-tracked `%cmd`/`%cmd &` via a new per-job `cwd`
  namespace file, alongside the existing `argv`/`env`.
- Real environment-variable support: `getenv(name)`, `setenv(name,
  value)`, `unsetenv(name)`, backed by a new `/env` namespace (Plan 9's
  own convention — env vars as real, bind-able, browsable files, seeded
  from 9sh's own process environment at startup) rather than hidden
  shell state. `%cmd`/`%cmd &`/`$cmd` subprocesses all see the current
  `/env` contents, not just an inherited snapshot — including
  `setenv("PATH", ...)`, which actually changes which binary gets
  resolved (a new `pathresolve` package, since Go's own command lookup
  otherwise always uses 9sh's own real `PATH`, before any per-command
  environment override is applied), not just what a child process sees
  about its own environment.
- `-repl`'s Ctrl-C now interrupts the currently running `%cmd`/`$cmd`
  (a real `SIGINT`, same as a normal shell) instead of killing the whole
  9sh process — previously there was no signal handling at all, so
  Ctrl-C hit Go's default "terminate" disposition. Scoped to `-repl`
  only for now; the pane multiplexer's kyu REPL pane needs asynchronous
  evaluation first (a separate, larger change) before an interrupt
  affordance can work safely there.
- New data-pipeline builtins: `last`/`skip`/`reverse`/`uniq`/`flatten`,
  `sum`/`min`/`max`/`avg`, `any`/`all`, `to_json`/`from_json`, and
  string ops `split`/`trim`/`replace`/`contains`/`join`. All follow the
  existing "explicit args..., then the input" pipe-stage convention
  (`where`/`select`/`take`/...); `sum`/`avg` promote `Int`->`Float`
  using the same rule kyu's own `+` already does, not a separate
  numeric-coercion path. `to_json`/`from_json` reuse and add to the
  JSON<->kyu-value conversion already used internally for job status
  decoding.
- `glob(pattern)` — namespace-native, not `filepath.Glob` against the
  real OS filesystem, matching how `cd`/`/env` also avoid raw-OS
  operations in favor of the namespace itself (most of it, like `/jobs`
  or a remote mount, has no corresponding OS path at all to search).
  Single-directory matching only (no recursive `**`), always an
  explicit namespace path — kyu has no "current namespace directory"
  concept to resolve a bare `*.go` against.
- `unbind DST` — the inverse of `bind`, clearing whatever's bound
  there. New `ns.Namespace.Unbind`, plus a kyu-level statement (a
  namespace-mutating verb stays a keyword, matching `bind` itself, not
  an ordinary builtin function).
- Closures gain default parameters (`{ |a, b = 10| a + b }`), evaluated
  per-call so a later default may reference an earlier parameter
  (`{ |a, b = a| ... }`). No separate named-function syntax: `name :=
  { ... }` already supports self- and mutual recursion (a name is
  resolved when the closure is *called*, not frozen at its creation),
  so default params were the one real capability gap, not a missing
  `func` keyword.
- `format(template, values...)` — positional `{}` string
  interpolation as a builtin, not new string-literal syntax (no
  lexer/parser changes).
- `exit_code()` — bash's `$?`, tracking only the last foreground
  `%cmd`/`$cmd` (a backgrounded `%cmd &`'s exit code is already on its
  own job record). Spelled as a function, not literal `$?` syntax,
  since `$` is already `$cmd`'s own sigil.
- A script's own arguments are now visible as `args` (a `List` of
  `String`) in the script's environment — `9sh script.kyu foo bar`
  sees `args == ["foo", "bar"]`.
- The TUI's kyu REPL pane gains tab completion (`Tab` — variables,
  builtins, and keywords; fills the longest common match, cycles
  through candidates on repeated `Tab`), reverse history search
  (Ctrl+R, bash's reverse-i-search), and live syntax highlighting of
  the input line as you type (already-submitted transcript lines are
  untouched — a live editing aid, not a retroactive recolor). Scoped
  to the TUI pane only: `-repl`'s plain `bufio.Scanner` has no raw
  terminal mode and no way to intercept a single keystroke or
  re-render mid-line, so giving it the same features would mean
  building it a real line editor first — a separate, larger
  undertaking, not done here. The pane now claims Tab for its own use
  (`tui.RawKeyClaimer`) rather than the usual global pane-focus
  navigation — `Ctrl+\` releases focus back to that, the same trade
  shell panes already make for real tab-completion in a hosted shell.

### Changed

- `&&`/`||` now chain by real exit status when an operand is a bare
  `%cmd` call — `%cmd1 && %cmd2` runs `%cmd2` only if `%cmd1` exited 0
  (`||`: only if it didn't), matching a shell. Previously `%cmd`'s
  result (its stdout `Bytes`) was always truthy regardless of exit
  code, so `&&`/`||` silently ran unconditionally rather than actually
  gating on success/failure — every other operand kind (a stored
  `%cmd` result included, once captured in a variable) still uses
  ordinary value-truthiness, unchanged. The chain's own result is
  always a `Bool`; a command's actual output isn't surfaced through
  `&&`/`||` at all (chaining is for control flow, not visibility) — use
  `if exit_code() == 0 { %cmd2 }` for that. Fixing this also closed a
  parser gap: `%cmd`'s argument-list parsing didn't know `&&`/`||` end
  the argument list, so `%cmd && ...` used to fail to parse at all.

### Fixed

- Job records now back `stdout`/`stderr` as live, read-only fields
  (alongside the existing `status`/`wait`/`ctl`/`argv`/`env`), so
  `(%cmd &) | wait` gives access to both streams the same way a
  foreground `%cmd` already returns stdout.
- A bare foreground `%cmd`'s stderr is no longer silently dropped — it's
  now read back from the job and forwarded to 9sh's own stderr, the
  same as a direct-exec (no-namespace) `%cmd` already did.
- The REPL (both `-repl` and the TUI kyu pane) now prints a `%cmd`
  result's actual output instead of the `<N bytes>` summary used
  elsewhere — a bare `%cmd` at the prompt is exactly the case where real
  output is wanted.

## [0.3.1] - 2026-08-30

### Added

- `dial(addr)` now also accepts a local Unix-domain-socket path (a bare
  absolute path, or one prefixed `unix:`) alongside the existing
  `host:port` form, for binding a locally-run 9P server (9ed, for
  example) into the namespace with no TLS handshake and no `9auth`
  identity involved — the socket's own file permissions are the trust
  boundary, the same category `dirfs`'s local-directory bind already
  sits in. `bind`'s `MountHandle` routing is unchanged; the dispatch is
  entirely inside `remote.Dial`
  ([sandgorgon/9sh#2](https://github.com/sandgorgon/9sh/issues/2)).
- New `-listen-unix path` flag (`remote.ListenUnix`): serves this
  shell's own namespace over a local Unix socket, restricted to this
  process's own UID (`chmod 0600`, plus an `SO_PEERCRED` check on every
  accepted connection on Linux), instead of requiring the full
  mutual-TLS/`9auth` machinery `-listen` needs for a same-machine
  consumer — another local 9sh, or any 9P-aware app that just wants to
  open files 9sh has bound. Serves the namespace exactly as assembled,
  including anything reached through an existing remote `/n/<host>`
  bind — a same-UID connection is trusted the way ssh-agent/gpg-agent
  forwarding already is
  ([sandgorgon/9sh#3](https://github.com/sandgorgon/9sh/issues/3)).
- When `-listen-unix` is active, its socket path is exported into 9sh's
  own environment as `_9SH_UNIX_SOCK`, inherited by every job it spawns
  (mirrors `SSH_AUTH_SOCK`'s discovery pattern) — a job 9sh itself
  starts can dial straight back into its own parent's namespace with no
  well-known path or extra configuration.

### Fixed

- Dialing or listening on a Unix-socket path over `sockaddr_un`'s
  108-byte limit now fails with an actionable error up front, instead
  of a bare `connect: invalid argument` from the syscall layer.
- `-listen-unix`'s `SO_PEERCRED` check no longer breaks the
  `darwin/amd64`/`darwin/arm64` build (Go's `syscall` package doesn't
  expose it outside Linux); non-Linux platforms fall back to the
  socket file's own permissions as the trust boundary.

## [0.2.1] - 2026-08-30

### Fixed

- kyu: `ast.DefineStmt` now carries `NameTok`, the identifier's own
  token, alongside the existing `':='`-stamped `Tok` — the one
  statement kind that previously had no AST field a caller could use
  to recover its true source start (every other statement kind
  already exposed this via `Tok` itself or via its `Target` expr).
  Matters for any tool doing position-accurate reconstruction from a
  kyu `Program` (editors, formatters, linters, source maps).

## [0.2.0] - 2026-08-30

### Added

- Two more namespace-aware panes: a job viewer ("+ jobs", spanning
  `/jobs` and every host bound under `/n`) and a session-history
  viewer ("+ history", reading `~/.config/9/session` back).
- kyu: `+` now concatenates two strings. Still errors on a string plus
  any other kind — no implicit stringification.
- Pane management, substantially reworked. Panes are arranged in a
  real 2D layout tree, not a single vertical stack:
  - Any title bar: `x` closes, `d`/`r` start a two-step split (pick
    direction, then the new sibling's kind — `s`=shell, `k`=kyu,
    `b`=browse, `j`=jobs, `h`=history, any other key cancels), `z`
    zooms/un-zooms that pane to fill the whole content area (every
    other pane's process keeps running, just out of view), `+`/`-`
    resizes along the split axis down to one visible content line
    (smaller than that, minimize instead), click/Enter minimizes
    (vertical-axis siblings only — see Fixed), F1-F9 jump keyboard
    focus straight to pane 1-9.
  - The control strip's "+" buttons now split the last pane in
    document order (alternating direction each time) instead of
    always appending a flat root-level row, so repeated clicks tile in
    both dimensions the same way a manual split does.
  - Every expanded pane draws its own complete box-drawing frame —
    `┌─ title ─┐` / `│ content │` / `└────────┘`, title embedded in
    the top border line — instead of a bare title-bar row.
  - A "theme" control-strip button flips between light/dark at
    runtime, no restart needed.
  - A "help" control-strip button opens a built-in, scrollable
    keybinding reference (a modal — Esc, `?`, `q`, or a click outside
    it closes).
- kyu REPL pane: real line editing, not just append/backspace —
  cursor movement (character- and word-wise: `←`/`→`, Ctrl+`←`/`→`),
  Home/End (Ctrl+A/Ctrl+E), Ctrl+W/Ctrl+U/Ctrl+K (kill word backward /
  to line start / to line end), Up/Down history recall (only outside a
  multi-line continuation), bracketed-paste support, scrolling the
  transcript independently of the input line (PageUp/PageDown, mouse
  wheel), and copying (Ctrl+C for the whole transcript, Alt+C for just
  what's currently visible — see [README](README.md) for why Alt, not
  Ctrl+Shift).
- Session history: a job run via `@host{}` now gets a local-side
  "proxy" linking record too (host, remote job id, argv, exit/signal),
  alongside the ordinary history line the remote peer's own session
  repo already recorded for it on its side.
- Session history records now carry a `detached` field, reflecting
  what was already true of the recording behavior itself (a `ctl
  detach`'d job was always still recorded — detach only ever meant
  "don't tie this job's lifetime to whatever's watching it," not
  "stop tracking it").
- `remote`: a three-tier permission model instead of write-or-nothing
  — `auth.PermPropose` is now enough to `Write`/`Create`, while
  `Remove`/`WStat` still require full `auth.PermWrite`. New
  `ListenWithRootPerms`, scoping a distinct authorized-peers file to
  one exported namespace root (e.g. `/local`) instead of the one
  connection-wide file `Listen` alone still uses.

### Fixed

- A pane that's a child of a horizontal split can no longer be
  minimized — collapsing its width to one column used to garble the
  title sideways with nothing readable. Its title bar drops the
  `▾`/`▸` chevron to reflect this; a pane in a vertical stack (the
  default) is unaffected.
- The kyu REPL pane's soft cursor was invisible on some terminal color
  schemes (bare reverse-video against the terminal's own unset default
  colors doesn't reliably read as a block). Now an explicit, theme-
  independent block color.
- The control strip's own background color used to be the *same* RGB
  value as a *focused* pane's title bar in both default themes — so a
  focused pane's title bar was visually indistinguishable from the
  always-visible strip above it. Now a genuinely distinct color.
- `-` resize used to be a no-op from the very first press: every new
  pane started already at resize's own floor. Panes now start with
  real headroom to shrink, down to a real one-content-line minimum
  (going smaller than that is minimize's job now, not `-`).
- Real stale-content ghosting on window resize (maximize, restore from
  minimized, etc. in a real terminal): `tui`'s renderer reset its own
  bookkeeping of "what the terminal shows" to blank on a size change,
  but never actually erased the real terminal, so leftover pixels from
  a differently-sized earlier frame could stay visible wherever the
  new layout didn't happen to repaint over them — see
  [sandgorgon/tui#9](https://github.com/sandgorgon/tui/issues/9).

### Changed

- Bumped `github.com/sandgorgon/9p` to v0.7.0, which adds
  `Fid.OpenFile`/`Fid.CreateFile`
  ([sandgorgon/9p#4](https://github.com/sandgorgon/9p/issues/4)).
  `remote/client_fs.go`'s `clientFile` now uses them directly instead
  of discarding its own fid and re-walking the whole path from the
  attach root by string just to obtain an I/O-capable `*client.File`
  — one real `Twalk` round-trip saved per `Open`, and for `Create`,
  one entire extra walk-for-metadata avoided outright (a plain fid
  clone plus one `Tcreate`, not walk-create-walk).
- Bumped `github.com/sandgorgon/tui` to v0.1.10, which fixes
  [sandgorgon/tui#3](https://github.com/sandgorgon/tui/issues/3) — the
  reconciler now preserves a keyed subtree's retained state (a live
  Terminal's pty included) even when it moves to a new parent across
  frames, so splitting a pane that hosts a running shell no longer
  kills and restarts it.
- Bumped `github.com/sandgorgon/9p` to v0.6.0 (adds a `-net` flag to
  `cmd/9pc`; no change to anything 9sh imports).
- Bumped `github.com/sandgorgon/tui` further, to v0.1.12, picking up
  `App.FocusIndex()`/`SetFocus(int)`
  ([sandgorgon/tui#5](https://github.com/sandgorgon/tui/issues/5)) and
  `Run()` honoring an `Update`-triggered `tui.FocusMsg`/`SetFocusCmd`
  ([sandgorgon/tui#7](https://github.com/sandgorgon/tui/issues/7)) —
  together, the API the F1-F9 pane-jump feature above is built on.
- Bumped `github.com/sandgorgon/tui` to v0.1.13, fixing the resize
  ghosting noted above.

## [0.1.0] - 2026-08-29

The v1 build-order plan (Phases 0-6) is complete: a runnable shell with its
own language, job control, per-process namespaces, remote namespace/auth
bridge, and dotfiles sync — see the [README](README.md#status) for what
"complete" does and doesn't mean here.

### Added

- **kyu**: lexer, parser, tagged-union value model (`Null`/`Bool`/`Int`/
  `Float`/`String`/`Bytes`/`Path`/`Duration`/`Ref`/`Record`/`List`), and a
  tree-walking evaluator. Structured `|` pipes with `where`/`select`/
  `sort_by`/`group_by`/`each`/`take`/`first`/`count`; closures; `%cmd` for
  external/legacy binaries; in-stream errors (`ErrorVal`, falsy by default)
  with `?` for abort-on-first-error.
- **`/jobs`**: a synthetic namespace exposing job control as files
  (`clone`, `ctl`, `status`, `events`, `wait`, `argv`, `env`, `stdin`,
  `stdout`, `stderr`) over a real `github.com/sandgorgon/9p` server —
  native-inproc and native-subprocess job kinds, growable multi-reader
  output streams, `Tflush`-cancelable `wait`.
- **Namespaces**: a pure-bind namespace tree (no FUSE, no OS mount table),
  built by `ns.Namespace` — union directories with Plan-9's before/after/
  replace disposition. kyu gains `bind SRC, DST[, before|after|replace]`
  and `a + b` namespace unions. `%cmd args &` backgrounds a job into a
  live record whose fields (`status`, `wait`, `ctl`, `argv`, `env`) are
  namespace-file reads/writes, not a snapshot. `checkout(path, closure)`
  materializes a namespace subtree to a real scratch directory for tools
  that need a real seekable path (editors, compilers), writing back
  whatever changed.
  Every command — foreground or backgrounded — is tracked as a job, so
  session history (below) sees ordinary `%cmd` use, not just `&`.
- **TUI pane multiplexer** (`9sh`, no flags, in a real terminal): a
  title-bar-per-pane layout hosting real PTYs (`tui`'s embedded VT100/
  xterm emulator) alongside two native, namespace-aware pane kinds — a
  kyu REPL pane and a namespace browser. Minimize/restore keeps a pane's
  process alive. Falls back to a line-based REPL on non-terminal stdin,
  or a script argument for headless runs; all entry points share one
  evaluation environment.
- **Session history** (`~/.config/9/session`): every job's terminal
  status is appended to a day-sharded, 9vcs-backed log — one branch per
  host, checkpointed on idle/timeout/exit. Requires the `9vcs` binary on
  `PATH`; degrades gracefully (prints a warning, shell still starts)
  without it.
- **Remote namespace + auth bridge** (`remote`, `dial`, `@host { ... }`):
  mutual TLS built on [`github.com/sandgorgon/9auth`](https://github.com/sandgorgon/9auth) —
  one per-install Ed25519 identity, known-peers/TOFU trust on connect,
  a global `authorized-peers` allowlist gating every attach at the TLS
  handshake itself. `dial(addr)` connects and returns a mountable handle;
  `bind h, /n/host` grafts a remote peer's namespace in exactly like any
  local backend. `@host { %cmd & }` runs a block's job creation against
  the bound remote's own `/jobs` — proxy jobs require no separate
  protocol, they fall directly out of the namespace bind.
- **Dotfiles/namespace-recipe sync** (`~/.config/9/ns`): `common.ky`, then
  `hosts/<hostname>.ky`, run as ordinary kyu against the shared session
  environment at startup — bind rules, aliases, and env defaults land as
  if typed at the REPL. A broken file is reported and skipped, never
  fatal to starting the shell. Sync itself (`9vcs sync`/`clone`/`offer`)
  is always a manual, user-triggered action against the plain `9vcs`
  CLI — this repo never shells out to it.
- `-version`, printing the build-time version — matching 9vcs's own
  `-X main.version=...` release convention.

### Fixed

Found by actually driving a real build interactively (a pty-scripted
driver first, then a human at the keyboard) rather than only the
headless `tui.App` test harness — the pane multiplexer, 9sh's actual
default entry point in a real terminal, had never been touched by
either before this release:

- Initial keyboard focus landed on the control strip's first button,
  not the kyu-repl pane's content — typing immediately after launch
  went nowhere until several Tabs/a click.
- The control strip and every pane's title bar rendered as blank rows
  (`tui.Focusable`'s mandatory 1-cell border left zero room for a
  `layout.Length(1)` row's own content).
- The kyu-repl pane never drew a cursor at all — `tui.App` unconditionally
  hides the real terminal cursor; every focus-aware text-entry widget is
  expected to draw its own.
- The control strip's background only extended to "quit", not the full
  pane width.

The control strip also now has its own background color, distinct
from a pane's title bar.
