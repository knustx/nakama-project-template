---
name: new-game
description: Turn a repository created from the template into one game's repository — game document on a genre, game-level CLAUDE.md and README, game module path and container names, and the genre's required decisions recorded by interviewing the team.
argument-hint: "<title> <genre>"
disable-model-invocation: true
---

# Instance the template for a game

Arguments: `$ARGUMENTS`. The first word is the title, as a lowercase-hyphenated slug (`<title>`). Derive the display name `<Title>` from it, or ask. The second word is the genre, matching `context/genres/<genre>.md`.

This rewrites the repository's `CLAUDE.md` and `README.md`, so it must run in a game repository, never in the template itself.

## 0. Preconditions

- If `context/games/` holds any document other than `_template.md`, stop: this repository already has a game.
- Run `git remote -v`. Tell the user that this converts the repository into a single game's repository and replaces `CLAUDE.md` and `README.md`. Ask them to confirm that it was created from the template for a game, and is not the template repository. Stop if they don't confirm.
- If no genre was given, list `context/genres/*.md` and ask. If the game fits no genre, stop and suggest adding the genre to the template repository first.
- If no remote named `template` exists, offer to add it (its URL is the template repository the user names), so future template updates can be merged.

## 1. Game document

Copy `context/games/_template.md` to `context/games/<title>.md`. Fill in `<Title>` and `<genre>`, and keep the sections and guidance comments. Leave `_template.md` in place: it's template-owned, and deleting it would conflict with future template merges.

## 2. Interview

Ask for the premise first. Then ask which of the genre's mechanics the title uses (the genre document's Mechanics table) and record them in Selected features: leaving one out is a decision too.

Then read the genre document's "Decisions a title records before implementing" table. If it has a "Needed for" column, interview only the rows marked `always` and the rows whose "Needed for" names a selected mechanic; record every other row as `n/a`, so a later change in scope shows what was skipped. Add one Decisions row per item. Ask about each, grouping related questions. Give options and a recommendation, and let the team defer any of them. Record each answer with who decided and today's date. Record a deferred item as `deferred`: features that depend on it will ask again. Fill in Vocabulary from the same conversation where the team has answers.

## 3. Game-level CLAUDE.md and README

- Replace `CLAUDE.md` with [templates/CLAUDE.md](templates/CLAUDE.md), filling in `<Title>`, `<title>`, and `<genre>`.
- Replace `README.md` with [templates/README.md](templates/README.md), filling in the same values and the premise.

The template's own `CLAUDE.md` and `README.md` describe maintaining the template, so don't merge them in.

## 4. Game identity in code and config

Ask for the Go module path (suggest `github.com/<owner>/<title>-server`). Then:

- Change the `module` line in `go.mod`, every import of the old module path in every `.go` file, including those under `internal/` (find them with `grep -rl <old-module-path> --include='*.go' . | grep -v vendor`), and `go_package` in `api/*.proto` (and the generated `*.pb.go` import paths if they reference it).
- Change `GOPRIVATE` in the `Dockerfile` to the new path.
- In `docker-compose.yml`, rename `container_name` values from `template_nk_*` to `<title>_nk_*`.
- Run `make check`.
- Configure the game's GitHub repository for `/land` (squash merges only, merged branches deleted):

  ```bash
  gh api -X PATCH repos/{owner}/{repo} -F allow_squash_merge=true -F allow_merge_commit=false -F allow_rebase_merge=false \
    -F delete_branch_on_merge=true -f squash_merge_commit_title=PR_TITLE -f squash_merge_commit_message=PR_BODY
  ```

  `gh` fills in `{owner}/{repo}` from the current repository's remote. Repository settings aren't copied from the template, so this step is required.

## 5. Reference features

Offer to remove the template's reference features:

- **Tic-tac-toe:** `match_handler.go`, `match_rpc.go`, `ai.go`, `api/xoxoapi.*`, and their registrations in `InitModule`.
- **Daily reward:** `daily_rewards.go`, `daily_rewards_test.go`, and its registration. Remove `rewardCollection` from the `exposure.Register` list in `main.go` with it. The core document and the `nakama-feature` skill point to it as the reference player command, so recommend keeping it until the game has its own command built on the same pattern.
- **Deposit:** the `internal/deposit` package and its `deposit.Register` call in `InitModule` (and `deposit.Collection` in the `exposure.Register` list). It is the reference for a receipt command with due work, so recommend keeping it until the game has its own.

- **Survival core** (the `internal/survival` package and its `survival.Register` call in `InitModule`): keep it when the genre is `survival-strategy`, and replace its placeholder names and numbers with the game document's Vocabulary and Tuning: the vocabulary block at the top of `internal/survival/tuning.go` (four resource slots, a producer for each, the storehouse, and the unit; the identifiers are roles, so a title edits the strings and nothing else), then `baseTuning`. `TestTuningNamesOnlyListedResources` and its neighbours in `tuning_test.go` fail on a name a table uses that `Resources` lacks. Remove the package, its `survival.Register` call, and `survival.Collection` from the `exposure.Register` list, for any other genre.

Always keep the infrastructure packages: `internal/rpcutil`, `internal/receipt`, `internal/exposure`, and `internal/duework`. If the game has no due work at all, the worker can stay running with no kinds registered. Remove only what the team agrees to, then run `make check`. If `internal/deposit` is removed, the `unused` linter will flag any helper nothing else calls: delete the helper or add the game's first command that uses it.

## 6. Report

List the files created and replaced, the decisions recorded, the decisions deferred, the identity changes, and the reference features removed. Suggest the first features to build with the `nakama-build` workflow, and remind the team to commit.
