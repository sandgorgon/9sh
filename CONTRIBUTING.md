# Contributing to 9sh

Thanks for helping. This is what you need to know before sending a
change.

## Getting started

```
git clone https://github.com/sandgorgon/9sh
cd 9sh
go build ./cmd/9sh
./9sh                     # the TUI; ./9sh -repl for a plain prompt
go test ./...
```

You need Go 1.26 or later. 9sh is developed on Linux; macOS builds and
mostly works, and reports from real Mac hardware are welcome.

## Branches and releases

- `master` is the only long-lived branch. Branch from it and open a
  pull request against it; CI must pass.
- A release is a pull request named "Prepare vX.Y.Z" that dates the
  CHANGELOG's `[Unreleased]` section and sets the version in the
  README's Status section, then an annotated tag `vX.Y.Z` on `master`,
  which builds the binaries and publishes the release.

## Before you send a pull request

```
gofmt -l .                # prints nothing
go vet ./...
go test -race ./...
```

CI runs the same.

## Where things live

| Directory | What |
|---|---|
| `cmd/9sh` | Startup: flags, the bootstrap, script, `-c`, `-repl` and TUI modes. |
| `kyu/` | The language: `lexer`, `parser`, `ast`, `value`, and `eval` (the evaluator and every builtin). |
| `replui/` | The TUI. |
| `nsfs/`, `job/`, `session/`, `remote/` | The namespace's own files (`/env`, `/config`, ...), jobs, session history, and serving and dialing other hosts. |
| `config/`, `dotfiles/` | `~/.config/9/config` and the startup `.ky` files. |
| `docs/` | The guide and the reference. |
| `examples/` | One runnable script per feature area. |

## Documentation

Every user-visible change belongs in the docs as well as the code:

- **A builtin or a piece of syntax** has an entry in `kyu/eval/docs.go`.
  That one table is `help(name)`, the TUI's `?` screen and
  `docs/reference.md`, which is generated from it. After changing it,
  regenerate the reference and commit the result:

  ```
  go test ./replui -run TestReferenceDocIsCurrent -update
  ```

  A test fails if a builtin has no entry or the reference is stale.
- **Something a new user meets** goes in the guide, `docs/guide.md`,
  in the section where they meet it. Check every example in it against
  a real `9sh`.
- **A new feature area** gets a script in `examples/` and a row in
  `examples/README.md`.
- **The CHANGELOG**, under `[Unreleased]`: what changed for the user,
  and why.
- The "The 9 family" section of the README is the same in every
  9-family repository, between `9-family:start` and `9-family:end`
  markers. Change it in all of them at once.

## Language changes

kyu is small on purpose. A change to the syntax should keep every
working program working (say how in the pull request), come with
parser and evaluator tests, and be described in `docs.go`, the guide
and the CHANGELOG. Prefer a builtin to new syntax when one will do.

## Reporting a problem

Open an issue with `9sh -version`, how you ran it (TUI, `-repl`, a
script), what you typed, what you expected and what happened.
