# Engineering workflow

These apply to every change in this repository.

## Branches and commits

- Work on a `feature/<short-name>` branch, for example `feature/daily-reward-streak`. If the current branch is `master`, create the feature branch before the first edit. Never commit to `master`.
- Keep commits small and focused, with a message that says what changed and why.
- Commit only when the user asks. To ship a branch, suggest `/land`: it commits pending work, passes `make check`, pushes, opens the PR, waits for CI, squash-merges, deletes the branch, and syncs `master`. The repository allows only squash merges and deletes merged branches automatically.

## Tests

- Write tests in the same change as the code. Pure rule functions get table-driven tests at their boundaries: just before, at, and after deadlines, empty and maximum state.
- Tests live beside the code (`foo.go` → `foo_test.go`) in `package main`.
- Handlers that call `nk` are verified at runtime with `/nakama-verify`. Test the pure functions they call instead of mocking `runtime.NakamaModule`.

## Lint and checks

- `make check` is the gate. It runs gofmt, `go vet`, golangci-lint, and `go test`, all with `-mod=vendor`. A change isn't done until it passes. Report the result.
- golangci-lint reads `.golangci.yml` at the repository root (v2 format). Run it with `make lint`. Lint `vendor/` and generated `*.pb.go` files are excluded by that config.
- Fix lint findings in the code. If a finding is a false positive, suppress just that line with `//nolint:<linter> // <reason>`, naming the specific linter and giving a reason. Never use a bare `//nolint`.
- Don't change `.golangci.yml` to silence a finding. The linter set is a template decision: propose the change to the user instead.
- CI (`.github/workflows/ci.yml`) runs `make check` with Go 1.27.3 and golangci-lint v2.15.0, and builds the Docker image to prove the plugin compiles with the pinned toolchain. When you change the Go or linter version, change it in CI too.
