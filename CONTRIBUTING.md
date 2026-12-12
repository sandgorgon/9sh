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
- To try a big change on real machines first, tag a release candidate,
  `vX.Y.Z-rc.N`, on any branch. It is built and published the same way,
  but as a pre-release: the last full release stays the latest for everyone
  else. It needs no "Prepare" pull request.

<!-- 9-release-policy:start (the same text is in every 9-family CONTRIBUTING; edit all of them together) -->
## When to release

This repository is one of the [9 family](README.md#the-9-family),
which releases by one policy, so a release always means something to
the people who install it:

- **Keep the development branch current; release for users.**
  Dependency bumps, test pins and documentation can land at any time.
  A release is tagged only for a change this project's users would
  notice: a feature, a fix, a breaking change, or a fix in a dependency
  that reaches them. A change that is only a dependency bump or only
  documentation waits for the next real release. (Go builds with the
  newest version of a library that anything requires, so a program
  needn't be released just to use a newer library.)
- **Batch.** Let changes collect, and release related repositories
  together, as one set, rather than one release per change.
- **Make breaking changes stand out.** A change that can break a user's
  setup or scripts goes first in its CHANGELOG entry, under
  `### Breaking`, with the one line that fixes it. Group them into as
  few releases as possible.
- **Check what users will see.** A change to how something looks is
  checked on screen, in both light and dark terminals, before its
  release, not only by tests.
- **After a release,** update the versions in 9ramfs's `e2e/go.mod` and
  run its end-to-end tests. That file is the one record of which versions
  were tested together, so don't repeat them in a README.
- **Say when a release needs a newer sibling,** in its CHANGELOG entry:
  which one, and from what version.
<!-- 9-release-policy:end -->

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
