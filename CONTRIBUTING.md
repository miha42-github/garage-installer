# Contributing

**[← README](README.md)**

## Code of Conduct

### Our Pledge

We are committed to providing a welcoming and inclusive environment for all contributors, regardless of experience level, gender, gender identity and expression, sexual orientation, disability, personal appearance, body size, race, ethnicity, age, religion, or nationality.

### Expected Behavior

- Use welcoming and inclusive language
- Be respectful of differing viewpoints and experiences
- Gracefully accept constructive criticism
- Focus on what is best for the community
- Show empathy towards other community members

### Unacceptable Behavior

- Trolling, insulting/derogatory comments, and personal or political attacks
- Public or private harassment
- Publishing others' private information without explicit permission
- Other conduct which could reasonably be considered inappropriate

---

## What to work on

garage-tui, in `garage-tui/`, is the project. The Deno wizard (`mod.ts`, `src/`)
is retired and takes no changes. Open items are in the
[roadmap](docs/plans/ROADMAP.md).

## Setup

Go 1.26 or newer. To try changes you need one or more throwaway nodes (Ubuntu
with Docker, or macOS with Colima); `garage-tui node-setup` prints how to
prepare one. Never develop against a cluster that holds data.

```bash
cd garage-tui && go run .
```

```bash
cd garage-tui && make test
```

```bash
cd garage-tui && make vet fmt
```

`make fmt` lists files that need `gofmt`. Formatting, `go vet` and the tests run
on every pull request.

## Checks on documentation

```bash
python3 scripts/check_docs.py
```

It runs on every pull request: links and anchors resolve, the examples parse,
and nothing tells a new cluster's user to use the wizard's region.

## Conventions

- garage-tui never uses sudo and never writes passwords to disk. Secrets are
  never logged or printed.
- Don't mock SSH or Docker in tests. Parsers are tested against real captured
  output, with host names and addresses replaced.
- A change to an installed cluster shows its plan and waits for the cluster
  name, and can be resumed.
- Every command in the TUI has a command-line form, and the other way round.
- Comments explain why, not what.
- Documentation says what has been run and what has not.

## Pull requests

Branch from `main`, keep one topic per pull request, and say how you checked it.
**The repository is public:** no real host names, user names, LAN addresses or
secrets in code, fixtures, documentation or commit messages.

## Reporting issues

Open an [issue](https://github.com/miha42-github/garage-installer/issues) with
the version, the command, what you expected and what happened. Remove host names,
addresses and secrets from any output.
