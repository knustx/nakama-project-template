# Nakama Go Game Template

A template for game servers written as Go plugins for [Nakama](https://heroiclabs.com/nakama/), with Claude Code context, skills, workflows, and agents built in. The template contains no game. A game team creates a repository from it, and that repository holds one game.

Adapted from [heroiclabs/nakama-project-template](https://github.com/heroiclabs/nakama-project-template) (Apache 2.0).

## What the template provides

- **A working Go plugin** pinned to Nakama 3.42.0, built and run with Docker Compose next to PostgreSQL 16.
- **Reference features**, which game repositories delete once they start:
  - a daily reward that commits a version-checked storage write and a wallet credit in one transaction
  - a time deposit: a retry-safe spend with a request receipt, whose payout a background worker applies while the player is offline
  - a tic-tac-toe authoritative match, with a match-finder RPC and a server-side player
  - session events
- **Layered Claude Code context**: core Nakama runtime rules and genre documents, plus a stub for a game document.
- **Claude Code assets** under [`.claude/`](.claude/): skills, workflows, agents, path-scoped rules, and project settings.

## Context layers

A game repository's `CLAUDE.md` imports exactly one document, and each layer imports the one below it:

```text
CLAUDE.md → context/games/<title>.md → context/genres/<genre>.md → context/core/nakama-go.md
```

| Layer | Lives in | Owns |
| --- | --- | --- |
| [Core](context/core/nakama-go.md) | Template | Nakama runtime facts for the pinned versions: the call boundary, storage and atomic commits, client API exposure, matches, background workers, build gotchas, what each check verifies |
| Genre, e.g. [survival strategy](context/genres/survival-strategy.md) | Template | Constructs shared by every title in the genre, the decisions each title must make, and genre skills |
| Game | Game repository only | One title's premise, decisions, vocabulary, selected features, tuning, client contract, and exposure policy. Created from [`context/games/_template.md`](context/games/_template.md). |

In this repository, `CLAUDE.md` imports the core document directly, so sessions here work on the template itself.

## Working on the template

- **Core** changes when the pinned Nakama version changes, or when a runtime fact is wrong or missing. Before relying on behavior the vendored interfaces don't declare, ask the `nakama-runtime-expert` agent. It checks upstream source at the pinned tag and records confirmed facts in its memory.
- **Add a genre** by creating `context/genres/<genre>.md`. Its first line is `@../core/nakama-go.md`. Include a "Decisions a title records before implementing" table (`/new-game` interviews from it) and a list of its skills. Put genre procedures in `.claude/skills/<genre>-<procedure>/`.
- **Change what a new game starts with** in `context/games/_template.md` (the game document stub) and `.claude/skills/new-game/templates/` (the game-level `CLAUDE.md` and `README.md`). Keep them in step with changes to the layers and assets.
- **Skills, workflows, agents, and rules** go in their `.claude/` folders. When you add one, list it in the core document's "Claude Code assets" table, or the genre's skills table, so sessions know it exists.
- **Keep each fact in one layer.** Core has no genre content, and genres have no title-specific names or numbers.

To check that a session picks up the context, start `claude` from the repository root and ask what the active context covers. To try a genre end to end, use a scratch repository created from the template rather than this one.

## Creating a game from the template

```shell
gh repo create <game> --private --template <owner>/nakama-project-template --clone
cd <game>
git remote add template https://github.com/<owner>/nakama-project-template.git
claude
/new-game <title> <genre>
```

`/new-game` turns the new repository into the game's repository. The team then commits the result. It:

- creates `context/games/<title>.md` from the game stub
- interviews the team for the genre's required decisions
- replaces `CLAUDE.md` and `README.md` with the game-level templates in [`.claude/skills/new-game/templates/`](.claude/skills/new-game/templates/)
- sets the game's Go module path and container names
- offers to delete the reference features

To take template improvements later:

```shell
git fetch template && git merge template/master
```

Merges stay clean as long as game repositories don't edit the template's layers (`context/core/`, `context/genres/`, `context/games/_template.md`, `.claude/`). A fix to those belongs upstream in the template. `CLAUDE.md` and `README.md` are game-owned after `/new-game`. If a merge conflicts on them, keep the game's version (`git checkout --ours CLAUDE.md README.md`).

## Prerequisites

- Docker Engine with Compose v2
- Go 1.27.3, the version in the Nakama 3.42.0 plugin builder. A newer local Go works for editing and `go vet`, but see [Changing versions](#changing-versions).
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

A local `go build` fails with `function main is undeclared`. That's expected for a plugin. The real build happens in the Docker image.

## Calling an RPC

```shell
.claude/skills/nakama-verify/scripts/rpc.sh rewards ''                # a new test device each time
.claude/skills/nakama-verify/scripts/rpc.sh rewards '' my-test-device # the same player again
```

The first daily claim returns `{"payload":"{\"coins_received\":500}"}`, and later calls the same day return `0`. You can also call RPCs from the console's [API Explorer](http://127.0.0.1:7351/apiexplorer). The HTTP request body is the RPC payload encoded as a JSON string, for example `--data '"{}"'`.

## Claude Code assets

| Asset | Kind | Use |
| --- | --- | --- |
| `/land` | skill | Ship the current `feature/` branch from the terminal: commit, `make check`, push, PR, wait for CI, squash-merge, delete the branch, sync `master` |
| `/new-game` | skill | In a game repository: create the game document and record the genre's decisions |
| `nakama-feature` | skill | Procedure for adding an RPC, hook, event, or storage-backed command |
| `nakama-match` | skill | Procedure for an authoritative match |
| `nakama-upgrade` | skill | Changing the Nakama, `nakama-common`, Go, or protobuf versions |
| `/nakama-verify` | skill | Build, start, check startup logs, and call RPCs. Runs only when invoked. |
| `survival-command`, `survival-deadline`, `survival-expedition`, `survival-map`, `survival-alliance`, `survival-encounter` | skills | Survival-strategy procedures: base commands, shared deadlines, expeditions, the shared map, alliances, and encounters |
| `nakama-build` | workflow | Plan → critique → implement → check → review → fix, using subagents. Stops and asks when the plan needs a design decision. |
| `nakama-review` | workflow | Review a change through several lenses, then try to refute each finding |
| `nakama-runtime-expert` | agent | Answers questions about pinned Nakama behavior from vendored and upstream source, and remembers confirmed facts |
| `nakama-reviewer` | agent | Reviews against core, genre, and game rules, and remembers recurring defect patterns |
| `engineering` | rule | Always loaded: work on `feature/` branches, write tests with code, pass `make check`, follow the `//nolint` policy, ship with `/land` |
| `pins-and-vendor`, `protobuf-api` | rules | Load when `go.mod`, `vendor/`, the `Dockerfile`, or `api/` are edited |
| `settings.json` | settings | Allows `make` checks, `go vet`, `go test`, `gofmt`, and `golangci-lint`, asks before any Docker command, and runs `gofmt` on edited Go files |

Agent memory in `.claude/agent-memory/` is committed. Facts the runtime expert confirms in the template reach game repositories when they merge from it.

## Project layout

| Path | Contents |
| --- | --- |
| `main.go` | `InitModule`: wires the packages together and registers the example features. Logic lives in `internal/` |
| `daily_rewards.go` | Reference for an atomic storage-and-wallet command |
| `internal/deposit` | Reference for a receipt command with deferred work (see its package comment) |
| `internal/survival` | The survival genre's compiled core: a base that produces and consumes offline under a world-event calendar, build, training, and heal queues, heroes with rarities and classes, expeditions, guardians by tier, attacks between players with protection and a defending garrison, alliances with roles, projects, and rallies, live battles through an authoritative match, and a shared map filtered per viewer with change hints over streams |
| `internal/rpcutil`, `internal/receipt`, `internal/exposure`, `internal/duework` | Infrastructure games keep: handler helpers, request receipts, client exposure hooks, and the due-work worker. [`internal/README.md`](internal/README.md) is the library guide: wiring order, the command shape, due work, and how to read the reference with `go doc` |
| `match_handler.go`, `match_rpc.go`, `ai.go` | Reference authoritative match |
| `session_events.go` | Session start and end events: one live socket per user, and a last-online record |
| `api/` | Protobuf payload definitions and generated code |
| `local.yml` | Nakama server config, including `shutdown_grace_sec` for the worker's shutdown hook |
| `context/core/`, `context/genres/` | Context layers the template owns |
| `context/games/_template.md` | Stub that `/new-game` copies in a game repository |
| `.claude/` | Skills, workflows, agents, rules, settings, agent memory |
| `vendor/` | Vendored Go dependencies (the build uses `-mod=vendor`) |

## Changing versions

A Go plugin loads only if it was built with the same Go version and shared dependency versions as the Nakama server binary. The `Dockerfile` pins both images to 3.42.0, `go.mod` pins `nakama-common` v1.49.0 and protobuf v1.36.12, and the `go` line in `go.mod` must not exceed 1.27.3. Follow the `nakama-upgrade` skill ([checklist](.claude/skills/nakama-upgrade/SKILL.md)), and update the core document's pins table in the same change.

## Nakama documentation

- [Go runtime](https://heroiclabs.com/docs/nakama/server-framework/go-runtime/) and its [function reference](https://heroiclabs.com/docs/nakama/server-framework/go-runtime/function-reference/)
- [Storage](https://heroiclabs.com/docs/nakama/concepts/storage/collections/)
- [Virtual wallet](https://heroiclabs.com/docs/nakama/concepts/user-accounts/#virtual-wallet)
- [Notifications](https://heroiclabs.com/docs/nakama/concepts/notifications/)
- [Authoritative multiplayer](https://heroiclabs.com/docs/nakama/concepts/multiplayer/authoritative/)

## License

Apache 2.0. See [LICENSE](LICENSE).
