# Examples

New to 9sh? The [guide](../docs/guide.md) teaches it step by step; these
scripts are for seeing one feature area at a time, and the
[reference](../docs/reference.md) lists every builtin.

Fourteen runnable `.ky` scripts, one feature area each, verified against
the real binary (not just written prose). Run any of them directly:

```
9sh examples/01_namespace_and_files.ky
```

| File | Covers |
|---|---|
| `01_namespace_and_files.ky` | `bind`, `glob`, `ls`, `stat`, `cat`, `format_time`/`humanize_time` |
| `02_jobs_and_processes.ky` | `%cmd`, `%(expr)` computed command names, backgrounding with `&` (subprocess and in-process jobs), `j.status`/`j \| wait`, `ps()`, `&&`/`\|\|` chaining, `exit_code()` |
| `03_data_pipelines.ky` | `where`/`select`/`sort_by`/`group_by`/`each`, `sum`/`min`/`max`/`avg`/`any`, `round` |
| `04_strings_and_formatting.ky` | `split`/`trim`/`join`/`contains`/`starts_with`/`ends_with`/`index_of`, `pad_left`/`pad_right`/`repeat`/`len`, `to_int`/`to_str`, `format`, turning a `%cmd`'s output into text |
| `05_control_flow_and_closures.ky` | `while`/`break`/`continue`, self-recursive closures, default parameters, `error()`/`?`, errors-as-values in a pipeline |
| `06_env_and_kyu_vars.ky` | `getenv`/`setenv`/`unsetenv` (real `/env` files), `vars()`/`unset()` (plain kyu variables) |
| `07_remote_and_local_namespaces.ky` | `dir()`, `join_path`/`path`/`Path + String`, `dial()`'s graceful-failure behavior — plus a commented sketch of working on another machine: authorizing it, `dial` with a fingerprint, `bind`, `@host{}`/`@(expr){}` (including a list of hosts), a detachable `&pty` session, `ps(/n/host/jobs)`, re-attaching by path, and `hosts_run` across many hosts |
| `08_script_args_and_file_ops.ky` | a script's own `args`, `cp`/`mv`/`rm`/`find`, and `cp`/`mv` *into* an existing directory |
| `09_namespace_introspection_and_safety.ky` | `write`/`append`, read-only binds (`bind ..., ro`), `binds()`, `which_bind()`, `dev` on `ls`/`stat`, `bind_log()`, `in_ns { ... }`, `source()` |
| `10_regex_and_collections.ky` | `match`/`capture`/`replace_re`, `range`, `zip`, `keys`/`values` |
| `11_pty_jobs_and_attach.ky` | `&pty`, `status.pty`, `ctl resize`, a `&pty` job's writable `stdin` field — plus, in a comment at the bottom (not run by the script, see below), how to try `attach(job)` yourself and detach with Enter `~.` |
| `12_host_paths.ky` | `host_path()`: a namespace `Path` back to a real OS path `String`, through a `dir()` bind and a path-bind, and handed to a real `%cmd` |
| `13_echo_and_shorthand.ky` | `echo` (printing as a script runs), `_` for a block's one argument, nested blocks |
| `14_streaming_pipes.ky` | Pipes as they run: endless commands, text as lines, `lines`, what stops early, how stages interleave |

## Important: script mode only prints the *last* expression (and what it echoes)

`9sh script.ky` runs the whole file as one program and prints, besides
whatever it `echo`es along the way, only the value of its final
statement — every `bind`/`:=` before that still
happens, it's just silent (see README.md's "Startup sequence" and
`kyu/eval/eval.go`'s `Eval`: "runs a full program and returns the
value of its last statement"). That's why each script here ends with
one `format(...)` call tying together everything it just set up,
rather than printing as it goes.

The interactive TUI and the plain `-repl` behave differently: each
submitted block prints its own result immediately, the way a real
REPL does. To see every intermediate step instead of just the final
summary line, open `9sh` (or `9sh -repl`) and paste each script in a
few statements at a time.

## Notes

- These are meant to be read, not just run — every non-obvious builtin
  has a one-line comment explaining *why* it works the way it does,
  matching README's own style.
- `07`, `08`, `09` and `12` bind real host locations (`dir("/tmp")`,
  `/local`) so they're fully self-contained and safe to run repeatedly
  — `08` copies `LICENSE` into a scratch path under `/tmp`, renames it,
  then removes it again, and `09` writes two small scratch files under
  `/tmp` and removes both, never touching anything in this repo.
- `09` shows `source()` running a file it just wrote itself. `source()`
  runs arbitrary kyu with your full authority, so `cat()` a file from a
  peer before sourcing it.
- None of these need `9vcs`, a remote peer, or any config beyond a
  fresh install's defaults.
- `11` is the one exception to "runs to completion on its own": `attach(job)`
  itself blocks until you detach or the job exits, so it can't be part of
  a script meant to finish and print one summary line the way every other
  example here does. `11` scripts everything *around* it instead (creating
  the `&pty` job, `ctl resize`, writing to its `stdin`) and documents the
  one line to actually try `attach()` with, interactively, in a comment.
