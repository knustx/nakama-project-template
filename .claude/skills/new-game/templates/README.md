# <Title> server

<Premise, in one or two sentences.>

The Nakama Go plugin for <Title>, a <genre> game. Built from the Nakama Go game template on Nakama 3.42.0 and PostgreSQL 16.

## Game design

The game's decisions, vocabulary, selected features, tuning, and client contract are in [context/games/<title>.md](context/games/<title>.md). That document is the source of truth for the team and for Claude Code. Update it in the same change as the code.

## Prerequisites

- Docker Engine with Compose v2
- Go 1.27.3, the version in the Nakama 3.42.0 plugin builder
- [Claude Code](https://claude.com/claude-code)
- [golangci-lint](https://golangci-lint.run/) v2 (`brew install golangci-lint`)
- `jq` and `curl`, for the RPC helper script

## Running the server

```shell
docker compose up -d --build nakama   # build the plugin and start Nakama and PostgreSQL
docker compose logs -f nakama         # look for "Startup done" and a "Registered ..." line per endpoint
docker compose down                   # stop
docker compose down -v                # stop and wipe the database
```

| Endpoint | Address |
| --- | --- |
| HTTP API | `127.0.0.1:7350` (server key `defaultkey`) |
| gRPC API | `127.0.0.1:7349` |
| Console | <http://127.0.0.1:7351> (`admin` / `password`) |

These keys and credentials are insecure local defaults. Replace them in `local.yml` before deploying anywhere else.

Checks that don't need Docker:

```shell
make check   # gofmt, go vet, golangci-lint, go test
```

## Calling an RPC

```shell
.claude/skills/nakama-verify/scripts/rpc.sh <rpc_id> '<json payload>' [device_id]
```

The RPC IDs and payloads are listed in the game document's Client contract table.

## Building features with Claude Code

Start `claude` in the repository root. Its context loads in layers: this game's document, then the <genre> genre document, then the core Nakama document.

| Task | Use |
| --- | --- |
| Build a feature end to end | `nakama-build` workflow |
| Follow a genre procedure (a command, a deadline, and so on) | The skills listed in the <genre> genre document's Skills table |
| Review a change | `nakama-review` workflow |
| Ship a feature branch (PR, CI, squash-merge, cleanup) | `/land` |
| Runtime verification | `/nakama-verify` |
| Change Nakama or Go versions | `nakama-upgrade` skill |
| Questions about Nakama behavior | `nakama-runtime-expert` agent |

When Claude raises a design decision, the answer is recorded in the game document.

## Template updates

`context/core/`, `context/genres/`, `context/games/_template.md`, and `.claude/` come from the template. Don't edit them here. Fix them upstream, then merge:

```shell
git fetch template && git merge template/master
```

This file and `CLAUDE.md` belong to the game. If a template merge conflicts on them, keep the game's version (`git checkout --ours CLAUDE.md README.md`).

## License

Apache 2.0. See [LICENSE](LICENSE).
