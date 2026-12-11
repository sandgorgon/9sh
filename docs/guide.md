# Learning 9sh

This guide teaches 9sh from the first launch to running programs on other
machines from your own terminal or 9mux pane. Read it in order the first
time; each section builds on the one before. Every example was run against
a real 9sh.

Once you know your way around, the [reference](reference.md) lists every
builtin and setting, and the [README](../README.md) covers each feature in
depth. [`examples/`](../examples/) has small scripts you can run.

**Contents**

1. [Start 9sh](#1-start-9sh)
2. [The prompt: values and variables](#2-the-prompt-values-and-variables)
3. [Files live in a namespace](#3-files-live-in-a-namespace)
4. [Run programs](#4-run-programs)
5. [Pipelines: work with structured data](#5-pipelines-work-with-structured-data)
6. [Jobs: run things in the background](#6-jobs-run-things-in-the-background)
7. [Interactive programs and sessions](#7-interactive-programs-and-sessions)
8. [Write kyu: functions, loops, errors, scripts](#8-write-kyu-functions-loops-errors-scripts)
9. [Make it yours: settings and dotfiles](#9-make-it-yours-settings-and-dotfiles)
10. [Work on another machine](#10-work-on-another-machine)
11. [9sh in 9mux](#11-9sh-in-9mux)
12. [When something goes wrong](#12-when-something-goes-wrong)

## 1. Start 9sh

Install a release binary or build from source (see the
[README](../README.md#install)), then run it in a terminal:

```
$ 9sh
```

You get 9sh's interactive TUI: one prompt filling the screen, with syntax
highlighting, history, and Tab completion. Three keys to know right away:

| Key | Does |
|---|---|
| `?` at an empty prompt | Help: every key, plus the language reference. Press `2` there to jump to the reference |
| Ctrl+R | Search your history. `↑`/`↓` step through matches |
| Ctrl+D at an empty prompt | Quit (or type `exit()`) |

Other ways to run it:

| Command | Gets you |
|---|---|
| `9sh -repl` | A plain line-by-line prompt, no TUI |
| `9sh script.ky arg1 arg2` | Runs a script and prints its last value |
| `9sh -version` | The version |
| `9sh -fingerprint` | This install's identity, for [section 10](#10-work-on-another-machine) |
| `9sh -serve -listen :2049` | No prompt: serve this machine to others ([section 10](#10-work-on-another-machine)) |

## 2. The prompt: values and variables

The language you type is called **kyu**. Every line is an expression, and
9sh prints its value:

```
9sh> 1 + 2
3
9sh> name := "world"
9sh> "hello " + name
hello world
9sh> format("hi {}, {} + {} = {}", name, 1, 2, 1 + 2)
hi world, 1 + 2 = 3
```

`:=` defines a variable; `=` changes one that exists. Values have types:
numbers, strings (`"..."`), booleans, lists (`[1, 2, 3]`), records
(`{name: "srv", port: 2049}`), and **paths** (`/local/notes.txt`, written
without quotes). A path and a string are different types on purpose; more
on that in the next section.

```
9sh> r := {name: "srv", port: 2049}
9sh> r.port
2049
9sh> "port " + to_str(r.port)
port 2049
```

`to_str` turns any value into a string. `+` doesn't mix strings and
numbers, so `to_str` (or `format`) is how you build text.

To print a line, use `echo`. It's a function like the others, so its
arguments go in parentheses, and it puts spaces between them:

```
9sh> echo("port is", r.port)
port is 2049
```

The prompt shows a line's value by itself, so at the prompt you rarely
need `echo`. It matters in scripts and loops, which don't print every
value (see [section 8](#8-write-kyu-functions-loops-errors-scripts)).

When you don't know a function, ask 9sh:

```
9sh> help("to_str").signature
to_str(value)  or  ... | to_str
9sh> help() | where { |d| d.name | contains("time") } | select("name")
```

## 3. Files live in a namespace

9sh doesn't show you the computer's filesystem directly. It shows you a
**namespace**: a tree you build by binding things into it. Local
directories, another machine's files, your environment variables, and
running jobs all appear in the same tree, and the same functions work on
all of them.

When 9sh starts, it binds a few things for you:

| Path | What it is |
|---|---|
| `/local` | The directory you started 9sh in |
| `/env` | Your environment variables, one file each |
| `/jobs` | Running and finished jobs |
| `/config` | Your settings file |
| `/ns` | What's bound where |
| `/session` | Your session history (when `9vcs` is installed) |

Look around with `ls`, `cat` and `glob`:

```
9sh> ls("/local/*") | select("name", "size", "is_dir")
[{name: notes.txt, size: 17, is_dir: false}, {name: src, size: 80, is_dir: true}]
9sh> cat(/local/notes.txt)
alpha
beta
gamma
9sh> glob("/local/src/*.go")
[/local/src/a.go, /local/src/b.go]
```

`ls` and `glob` take a pattern as a string (`"/local/*"`); `cat` takes a
path (`/local/notes.txt`).

### Bind things where you want them

`bind SOURCE, DESTINATION` puts something at a path:

```
9sh> bind /local/src, /code              # another name for a directory
9sh> bind dir("/var/log"), /logs          # any real directory, by its OS path
9sh> ls("/code/*.go") | select("name")
9sh> unbind /logs
```

`dir("...")` takes a real filesystem path as a string; everything else
uses namespace paths. Bindings last until you unbind them or quit, and
`binds()` lists them.

To try something without keeping it, bind inside `in_ns`: the block gets
a private copy of the namespace, which disappears when the block ends.

```
9sh> in_ns { bind dir("/tmp"), /code; ls("/code/*") | count }
```

### Paths are always absolute

There is no "current directory" in the namespace. Every path starts at
`/`, so `bind src, /code` doesn't mean `./src`. Here `src` is a variable
name. To build paths from parts, add a string to a path:

```
9sh> proj := /local/src
9sh> proj + "a.go"
/local/src/a.go
```

### Change files

```
9sh> write(/local/todo.txt, "buy milk\n")
9sh> append(/local/todo.txt, "call home\n")
9sh> cp(/local/todo.txt, /code)          # copies into the directory
9sh> mv(/code/todo.txt, /code/done.txt)
9sh> rm(/code/done.txt)
9sh> mkdir(/local/a/b/c)                 # creates parents too
```

These work the same on any bound path, including another machine's files
([section 10](#10-work-on-another-machine)).

## 4. Run programs

A `%` in front of a name runs a program:

```
9sh> %ls "-l"
9sh> %echo "hello there"
hello there
9sh> %wc "-l" "notes.txt"
3 notes.txt
```

**Quote every argument.** `%echo hello` passes the *variable* `hello`,
which usually doesn't exist (`undefined variable "hello"`). Flags are
strings too: `"-l"`. Variables work as arguments directly:
`%grep pattern file` when `pattern` and `file` are variables.

Programs run in the directory 9sh started in. Change it with
`cd("/some/dir")`; `pwd()` shows it. This is only where programs run; it
doesn't change any path in the namespace.

### Use a program's output

A program's output is shown as it arrives. Pipe it into a list function
(see [Pipelines](#5-pipelines-work-with-structured-data)) to work with it
line by line:

```
9sh> %ls | where { _ | contains("notes") }
notes.txt
9sh> files := %ls | lines
9sh> files
[notes.txt, src]
9sh> %tail "-f" "app.log" | where { _ | contains("ERROR") }    # Ctrl+C to stop
```

Each line is text, so turn lines into numbers before adding them up:
`%seq "1" "4" | each(to_int) | sum`.

For the output as one piece of text, use `to_str`:

```
9sh> %hostname | to_str | trim
Stargazer
```

### Exit codes and chaining

```
9sh> %grep "beta" "notes.txt"
beta
9sh> exit_code()
0
9sh> %make && %make "install"        # second runs only if the first succeeded
9sh> %false || %echo "it failed"     # second runs only if the first failed
```

### Programs can't see the namespace

Ordinary programs only see real files. Handing one a namespace path is
caught:

```
9sh> %cat /code/a.go
error: %cat: argument 0 (/code/a.go) is a namespace path, not a real filesystem path ...
```

Use 9sh's own functions (`cat(/code/a.go)`) instead, give the program a
real path as a string, or use `checkout`, which copies the file to a real
temporary location for the length of a function:

```
9sh> checkout(/code/a.go, { |p| %wc "-c" p }) | to_str | trim
13 /tmp/9sh-checkout-1988477131/a.go
```

### Fullscreen programs

Programs that take over the screen (`vim`, `htop`, `less`, `man`, `ssh`,
...) are listed in the `fullscreen_programs` setting. They get the real
terminal until they exit, and they *can* take namespace paths: 9sh copies
the file out and writes your changes back.

```
9sh> %vim /code/a.go
9sh> %htop
```

## 5. Pipelines: work with structured data

`|` passes a value into the next function as its last argument. Most 9sh
functions return lists and tables (lists of records) rather than text,
so you filter and sort by field name, not by column position:

```
9sh> [1, 2, 3] | each { |x| x * 2 }
2
4
6
9sh> ls("/code/*.go") | sort_by("size") | select("name", "size")
{name: b.go, size: 2}
{name: a.go, size: 13}
9sh> ls("/local/*") | where { |f| !f.is_dir } | count
1
9sh> cat(/local/notes.txt) | where { |l| l | starts_with("b") }
beta
```

The prompt shows what comes out of a pipe one item per line. Keep it in a
variable and it's a list again: `x := [1, 2, 3] | each { |x| x * 2 }` makes
`x` `[2, 4, 6]`.

`{ |x| ... }` is a function; `where`, `each`, `sort_by` and friends call
it for every element. For a one-parameter function there's a shorter
way to write it: leave out `|x|` and call the element `_`.

```
9sh> [1, 2, 3] | each { _ * 2 }
2
4
6
9sh> ls("/local/*") | where { !_.is_dir } | count
1
```

Inside a block within a block, `_` is the inner one's. Name the
parameter when you need the outer one too, or when a name makes the
function clearer. The functions you'll use most:

| Function | Does |
|---|---|
| `where { \|r\| ... }` | Keeps the rows where the function is true |
| `select("a", "b")` | Keeps only those fields |
| `sort_by("field")`, `reverse` | Orders rows |
| `each { \|r\| ... }` | Transforms every element |
| `count`, `first`, `last`, `take(n)` | Picks or counts |
| `sum`, `min`, `max`, `avg` | Numbers |
| `group_by("field")`, `uniq` | Groups and de-duplicates |
| `from_json`, `to_json` | JSON in and out |

The [reference](reference.md#data-pipelines) has the full list.

### Items move one at a time

A pipe doesn't wait for one stage to finish before it starts the next.
Each item goes through as soon as it exists, so you see results while a
slow command is still running, and endless input is fine:

```
9sh> %yes | take(2)
y
y
9sh> range(1, 1000000000) | where { _ % 7 == 0 } | first
7
```

`take`, `first`, `any` and `all` stop everything before them once they
have what they need. `sort_by`, `group_by`, `reverse` and `join` have to
see everything first, and so does a function of your own: it receives an
ordinary list or text. Keeping the result, `x := %yes`, means holding all
of it, so don't do that with something endless.

## 6. Jobs: run things in the background

Put `&` after a command to run it in the background. You get a **job
record** back right away:

```
9sh> j := %sleep "5" &
9sh> j.status.state
running
9sh> j | wait
9sh> j.status.exit_code
0
```

A job's fields read live from `/jobs/<id>/`, so `j.status` is always
current. The useful ones:

| Field | Is |
|---|---|
| `j.status` | A record: `state`, `exit_code`, `pid`, `argv`, times |
| `j.stdout`, `j.stderr` | Its recent output, once it finishes (`j.stdout \| to_str`) |
| `j \| wait` | Waits for it to finish |
| `j.ctl = "kill"` | Stops it (also `"stop"`, `"resume"`, `"signal HUP"`) |

A job keeps the last 1 MiB of its output (the `job_output_limit`
setting), to look at. If you need all of a lot of output, send it to a
file: `%sh "-c" "make > make.log 2>&1" &`.

`ps()` lists every job as a table:

```
9sh> ps() | where { |p| p.state == "running" } | select("id", "argv")
```

Any kyu code can run in the background too, not only programs:

```
9sh> k := { range(1000) | sum } &
9sh> k | wait
9sh> k.stdout | to_str
```

## 7. Interactive programs and sessions

A background job normally has no terminal, so interactive programs (a
shell, `htop`, a REPL) don't work in it. `&pty` gives the job a real
terminal, and `attach` connects you to it:

```
9sh> s := %bash &pty
9sh> attach(s)
```

You're now typing into that bash. To leave it running and get your 9sh
prompt back, press **Enter, then `~.`** (the same escape as ssh). Run
`attach(s)` again to go back in; everything it printed meanwhile is there.
The job ends when the program exits.

You can also type into a pty job without attaching: `s.stdin = "ls\n"`.

## 8. Write kyu: functions, loops, errors, scripts

### Functions

A function is a value. Parameters go between `|...|` and can have
defaults:

```
9sh> add := { |a, b = 10| a + b }
9sh> add(1)
11
9sh> add(1, 2)
3
```

### Operators

| | |
|---|---|
| Arithmetic | `+ - * / %`; `/` between whole numbers drops the remainder |
| Joining | `+` also joins strings, lists and paths: `/n + "web1"` is `/n/web1` |
| Comparison | `== != < > <= >=` |
| Logic | `&& \|\| !`, which stop as soon as the answer is known |
| Default | `a ?? b` is `a`, or `b` when `a` is null or an error |

Only `false`, `null` and an error count as false: `0`, `""` and `[]`
are true. So
`where { _.size > 0 || _.is_dir }` keeps non-empty files and every
directory.

`??` fills in a default for something missing or failed:

```
9sh> to_int("x") ?? 0
0
9sh> [] | first ?? "none"
none
```

It applies to the whole pipeline on its left, and doesn't hide a
mistake like a misspelled field name: that's still an error.

`getenv` returns null for a variable that isn't set, so `??` gives it
a default. A variable set to `""` keeps its empty value:

```
9sh> getenv("EDITOR") ?? "vi"
vi
```

### Conditions and loops

```
9sh> if 2 > 1 { "yes" } else { "no" }
yes
9sh> i := 0
9sh> while i < 3 { i = i + 1 }
9sh> i
3
```

`break` and `continue` work in `while`. There's no `for`: use `each` over
a list, or `range(n)`.

### Errors are values

A failing call returns an error value instead of stopping everything:

```
9sh> to_int("x")
error: to_int: "x" is not a valid integer
9sh> f := { |n| if n < 0 { error("negative") } else { n } }
9sh> f(-1)
error: negative
```

Put `?` after a call to stop at an error instead: with
`n := to_int(s)?`, a bad `s` stops the script (or the block or background
job it's in) right there and reports the error.

### Scripts

A script is a file of kyu. Its arguments are in `args`, always as
strings:

```
# count.ky: count the lines of each file given
args | each { |f| {file: f, lines: cat(path(f)) | trim | split("\n") | count} }
```

```
$ 9sh count.ky /local/notes.txt
```

`path("...")` turns a string into a namespace path. A script prints what
it `echo`es, as it runs, and its last value:

```
# greet.ky
args | each { echo("hello", _) }
echo("done")
```

Any other value is dropped, even `%cmd` output, so `echo` it to see it:
`echo(%date)`. If the last value is an error, it goes to stderr and the
script exits with status 1. An error from an earlier line doesn't stop
the script or change its status unless the call ends in `?`. `exit(3)`
exits with status 3. `source(/local/lib.ky)`
runs another file's code in your session.

## 9. Make it yours: settings and dotfiles

9sh reads three kinds of files at startup, all under `~/.config/9/`:

| File | For |
|---|---|
| `config/config.ky` | Settings. Created with defaults on first run |
| `ns/common.ky` | Your own setup, run on every machine |
| `ns/hosts/<hostname>.ky` | Setup for one machine only, run after `common.ky` |

Settings you might change in `config.ky`:

| Setting | Default | Does |
|---|---|---|
| `fullscreen_programs` | `["vim", "htop", "less", ...]` | Programs that get the whole screen |
| `history_mode` | `"all"` | `"unique"` keeps one copy of each command in history |
| `job_output_limit` | `1048576` | Bytes of recent output each job keeps (`0` = all) |
| `transcript_limit` | `10000` | Lines kept on screen to scroll back through (`0` = all) |
| `finished_jobs_limit` | `100` | Finished jobs kept in `/jobs` and `ps()` (`0` = all) |

A `common.ky` holds the binds and variables you want every time:

```
# ~/.config/9/ns/common.ky
bind dir("/home/me/projects"), /p
fullscreen_programs := fullscreen_programs + ["btop"]
setenv("EDITOR", getenv("EDITOR") ?? "vim")   # unless already set
```

After editing these files, `source_config()` runs them again without
restarting. A broken file prints a warning at startup; it never stops 9sh
from starting.

## 10. Work on another machine

This is where the namespace pays off. You connect to a 9sh running on
another machine, bind its namespace at `/n/<name>`, and then:

- its files are paths you can `ls`, `cat`, `cp` and edit;
- `@name { ... }` runs programs *there*, with their output coming back to
  your prompt;
- fullscreen programs (`htop`, `vim`, a shell) run there and show up in
  your terminal or 9mux pane;
- sessions keep running there while you're away.

No ssh is involved: the two 9sh's talk 9P over mutual TLS, and each side
has to approve the other once.

The examples below use a host called `buildbox`. Do steps 1 to 3 once
per host.

### Step 1: let your machine in

Each 9sh install has an identity, created on first use. Print yours on
**your machine**:

```
you$ 9sh -fingerprint
d7e54a1ef84163729980fe7d31319f6f693f73f2f42fecb291c895f146952e47
```

On **buildbox**, add that fingerprint to `~/.config/9/authorized-peers`,
followed by what it's allowed to do:

```
buildbox$ mkdir -p ~/.config/9
buildbox$ echo "d7e54a1e...952e47 write" >> ~/.config/9/authorized-peers
```

| Permission | Allows |
|---|---|
| `read` | Looking only: list and read files, read job status |
| `propose` | Also writing and creating files, and running programs. No deleting or renaming |
| `write` | Everything |

Use `write` for a machine you work on. Changes to this file apply the
next time 9sh starts on buildbox.

### Step 2: start 9sh on the host

On buildbox, start 9sh in server mode, listening on a port:

```
buildbox$ 9sh -serve -listen :2049
2026-12-02 23:48:35 9sh: serving (version v0.20.0, pid 46080)
2026-12-02 23:48:35 9sh: listening on :2049 (mutual TLS)
2026-12-02 23:48:35 9sh: this host's fingerprint: 6c03496bf0608729...
2026-12-02 23:48:35 9sh: 1 authorized peer(s), from /home/me/.config/9/authorized-peers (read at startup)
```

`-serve` runs 9sh's usual startup (your `config.ky` and dotfiles, so
their binds are served too), then has no prompt: it only serves, and
logs each peer that connects or is refused. It prints this host's
fingerprint, which you need in step 3. Ctrl+C or SIGTERM stops it, and
any jobs still running in it are killed. It ignores SIGHUP and never
reads its input, so `9sh -serve -listen :2049 > ~/9sh.log 2>&1 &` keeps
running after you close the terminal.

Programs you run through it run as this user, in the directory 9sh was
started in, with its environment.

**Without systemd or root.** `-serve` needs only your own user and a
port above 1024. Start it in the background, and it keeps running after
you close the terminal or ssh session:

```
buildbox$ nohup 9sh -serve -listen :2049 >> ~/9sh-serve.log 2>&1 &
```

Stop it with `kill <pid>` (the pid is in the log's first line); that's a
clean shutdown. Running it in a tmux or screen window works too. To start
it at boot, add a line with `crontab -e`, if the host lets you use cron:

```
PATH=/home/me/.local/bin:/usr/local/bin:/usr/bin:/bin
@reboot cd ~ && 9sh -serve -listen :2049 >> ~/9sh-serve.log 2>&1
```

Set `PATH` there: cron starts jobs with a minimal one, and it's the
`PATH` every program you run on buildbox gets. Two limits: nothing
restarts it if it crashes, and some hosts kill all your processes when
you log out (`KillUserProcesses=yes` in `/etc/systemd/logind.conf`). On
such a host, `loginctl enable-linger $USER` keeps them running, if the
admin allows it.

**With systemd.** To start it at boot, restart it if it fails, and keep it
running after you log out, make it a systemd user service (no root
needed). Put this in `~/.config/systemd/user/9sh.service`:

```
[Unit]
Description=9sh serving its namespace
After=network-online.target

[Service]
ExecStart=%h/.local/bin/9sh -serve -listen :2049
WorkingDirectory=%h
Environment=PATH=%h/.local/bin:/usr/local/bin:/usr/bin:/bin
Restart=on-failure

[Install]
WantedBy=default.target
```

```
buildbox$ systemctl --user enable --now 9sh
buildbox$ loginctl enable-linger $USER     # keep it running when you're logged out
buildbox$ journalctl --user -u 9sh -f       # its log
```

Set `PATH` in the unit: a service starts with a minimal one, and it's the
`PATH` every program you run on buildbox gets. After editing
`authorized-peers`, `systemctl --user restart 9sh`.

You can also run plain `9sh -listen :2049` in a terminal you keep open
there (a 9mux pane, tmux or screen): it serves the same way, and you
keep a prompt on buildbox too.

Things to know before you open a port:

- Only fingerprints in `authorized-peers` get past the TLS handshake;
  nobody else sees anything.
- A peer sees the host's **whole** namespace, including `/env` (which
  can hold secrets) and `/jobs`. `-listen-root /work` limits it to one
  path, and `-listen-ro` makes it read-only. Both cut back what you can
  do; for running programs remotely, leave them off.
- The port must be reachable from your machine (firewall rules).

### Step 3: connect

Get the host's fingerprint: `-serve` printed it when it started, or run
`9sh -fingerprint` **on buildbox**. Then, on your machine, dial the host with that fingerprint
and bind it:

```
9sh> bind dial("buildbox:2049", "6c03496bf0608729ddc4bfd2960ab17a2af435c728956ff2a7c15d9c9436844e"), /n/buildbox
```

9sh checks that buildbox presents exactly that fingerprint and
remembers it in `~/.config/9/known-peers`. From then on, the address is
enough:

```
9sh> bind dial("buildbox:2049"), /n/buildbox
```

If you dial a new host without the fingerprint, the TUI refuses and
shows you the fingerprint it was offered, so you can compare it with the
host's. The plain `-repl` asks instead. If a host's fingerprint ever
changes, 9sh refuses loudly; find out why before you remove the old line
from `known-peers`.

To connect at every start, put the short form in `common.ky`. If the host
is down, that line prints one warning and the rest of your startup goes on.

### Use its files

The host's namespace is now at `/n/buildbox`, with its own `/local`,
`/env` and `/jobs` under it:

```
9sh> ls("/n/buildbox/*") | select("name")
[{name: config}, {name: env}, {name: jobs}, {name: local}, {name: ns}, {name: session}]
9sh> cat(/n/buildbox/local/r.txt)
9sh> cp(/n/buildbox/local/build.log, /local)         # host to here
9sh> cp(/local/patch.diff, /n/buildbox/local)        # here to host
9sh> write(/n/buildbox/local/notes.txt, "made here\n")
```

`/n/buildbox/local` is the directory 9sh was started in on buildbox.

### Run programs there

`@buildbox { ... }` runs the programs in the block on buildbox. Their
output comes back to you as usual:

```
9sh> @buildbox { %uptime }
9sh> @buildbox { %hostname } | to_str | trim
buildbox
```

`@buildbox` is short for `@/n/buildbox`. The short form only takes a
plain name; for a mount like `/n/build-box` or `/n/box.lan`, write the
path: `@/n/build-box { ... }`.

Remote programs run with the **host's** environment, in the directory the
host's 9sh runs in. Your local `cd()` and `setenv()` don't follow them
there; to change the host's environment, write its `/env`
(`write(/n/buildbox/env/RUST_LOG, "debug")`).

Background jobs work the same way, and their records work from here:

```
9sh> j := @buildbox { %make "release" & }
9sh> j.status.state
running
9sh> j | wait
9sh> j.stdout | to_str
9sh> ps(/n/buildbox/jobs) | select("id", "argv", "state")
```

`ps()` on its own lists your local jobs; give it a host's `jobs`
directory to list that host's.

A block's output can go into a pipe that runs here, while the program is
still running there. To follow a log on the host:

```
9sh> @buildbox { %tail "-f" "/var/log/app.log" } | where { _ | contains("ERROR") }
```

This needs a 9sh of the same version on both machines.

### Fullscreen programs there

A program in `fullscreen_programs` runs on the host and takes over your
screen until it exits:

```
9sh> @buildbox { %htop }
9sh> @buildbox { %vim "/etc/hosts" }     # the host's /etc/hosts, edited in place
9sh> @buildbox { %bash }                  # a shell on buildbox
```

Every key goes to the program. When it exits you're back at your prompt,
and `exit_code()` has its exit status.

### Sessions you can leave and come back to

To leave a remote program running, start it with `&pty` and `attach` to
it:

```
9sh> s := @buildbox { %bash &pty }
9sh> attach(s)
```

Press **Enter, then `~.`** to detach: you're back at your prompt and the
shell keeps running on buildbox. `attach(s)` takes you back.

If you no longer have `s` (you restarted 9sh, or you're in another 9mux
pane), attach by the job's path instead:

```
9sh> ps(/n/buildbox/jobs) | where { |p| p.state == "running" } | select("id", "argv")
[{id: 3, argv: [bash]}]
9sh> attach(/n/buildbox/jobs/3)
```

A long-running session doesn't grow without end on the host: it keeps
the last `job_output_limit` bytes (1 MiB by default, set in the **host's**
`config.ky`), and `attach` asks the program to redraw. Finished jobs are
cleared out after `finished_jobs_limit` of them.

### Several hosts at once

`hosts_run` runs a block on every host in a list, all at once, and gives
you one row per host:

```
9sh> hosts := ["web1", "web2", "db1"]
9sh> hosts_run(hosts, { %uptime })
[{host: web1, ok: true, exit_code: 0, output: " 10:02 up 3 days, ...", error: },
 {host: web2, ok: true, exit_code: 0, output: " 10:02 up 9 days, ...", error: },
 {host: db1, ok: false, exit_code: null, output: , error: dial: ... connection refused}]
```

The rows are a table, so the usual pipeline functions work on them:

```
9sh> hosts_run(hosts, { %df "-h" "/" }) | where { |r| !r.ok } | select("host", "error")
9sh> hosts_run(hosts, { %uname "-r" }) | group_by("output")
```

A host in the list can be:

| You give | It means |
|---|---|
| `"web1"` | The host bound at `/n/web1` |
| `/mnt/ci` | Whatever is bound at that path |
| `"web1:2049"` | Dial that address, just for this call (pin its fingerprint once first, with `dial`) |

A host that's down, unbound or refuses you is a row with `ok: false` and
the reason in `error`; the others still run. `ok` is true when the block's
last command exited 0. Hosts it dialed itself, and anything the block
binds, are gone when it returns; hosts you bound before are left alone.

To go one host at a time (a rolling restart, say), pass `false`. The
block can take the host as a parameter:

```
9sh> hosts_run(hosts, { |h| %systemctl "--user" "restart" "app"; %sleep "10" }, false)
```

In parallel, each host's block gets its own copy of your variables, so
assigning one inside the block doesn't change yours; use the returned
rows instead. One at a time, the block runs in your own scope.
Fullscreen programs can't run inside `hosts_run`, since several hosts
can't share one screen.

`@(...)` takes a computed path too, for when you want plain `each`:

```
9sh> hosts | each { |h| @(/n + h) { %uptime } | to_str | trim }
```

### Same machine: Unix sockets

For two 9sh's (or 9sh and another tool) on the same machine, a Unix
socket needs no fingerprints; only your own user can connect:

```
$ 9sh -listen-unix $XDG_RUNTIME_DIR/9sh.sock          # with a prompt
$ 9sh -serve -listen-unix $XDG_RUNTIME_DIR/9sh.sock   # or without one
9sh> bind dial("/run/user/1000/9sh.sock"), /n/main
```

## 11. 9sh in 9mux

[9mux](https://github.com/sandgorgon/9mux) is the terminal multiplexer
made to go with 9sh: run `9sh` in any pane and everything in this guide
works there, fullscreen programs and `attach` included. A good layout for
remote work is a pane per host, each with its own `@host` sessions, plus
a pane showing a job table. Point a 9mux browsing pane at a 9sh started
with `-listen-unix` to see that 9sh's `/jobs` live:

```
# ~/.config/9mux/config
jobs = browse unix:/run/user/1000/9sh.sock
```

## 12. When something goes wrong

| You see | Means | Do |
|---|---|---|
| `undefined variable "hello"` after `%cmd hello` | Unquoted words are variable names | Quote it: `%echo "hello"` |
| `... is a namespace path, not a real filesystem path` | Programs can't see the namespace | Use `cat()`/`cp()`, a real path as a string, or `checkout(path, { \|p\| ... })` |
| `trim: expected a string input, got bytes` | Program output is bytes | `\| to_str` first |
| `cannot apply + to string and int` | `+` doesn't convert | `to_str(n)` or `format("{}", n)` |
| `bind: dial: ... is a new peer, presenting fingerprint ...` | First connection to this host | Check the fingerprint with `9sh -fingerprint` on the host, then dial with it as the second argument |
| `remote error: tls: bad certificate` | The host doesn't list your fingerprint (its `-serve` log says `refused connection from ...`) | Add `9sh -fingerprint`'s output to the host's `~/.config/9/authorized-peers`, then restart 9sh there |
| `REMOTE FINGERPRINT HAS CHANGED` | The host presents a different identity than last time | Find out why; if it's expected, remove its line from `~/.config/9/known-peers` |
| `@buildbox: ... (is /n/buildbox bound? ...)` | Nothing is bound at that path | `bind dial("buildbox:2049"), /n/buildbox` |
| `hosts_run` row: `... (is /n/web1 bound?)` | That name isn't bound | Bind it first, or give its address (`"web1:2049"`) |
| `attach: ... has no pty` | The job was started with `&`, not `&pty` | Start it with `&pty` |
| A Ctrl+C copies the screen instead of stopping something | Ctrl+C copies when nothing is running | It interrupts a running command; Alt+C copies the visible part |

Still stuck? `help("name")` explains any builtin, and the
[README](../README.md) has the details behind every feature.
