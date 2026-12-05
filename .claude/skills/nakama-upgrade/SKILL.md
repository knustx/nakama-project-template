---
name: nakama-upgrade
description: Change a pinned version in this Nakama Go plugin — the Nakama server and plugin builder image, nakama-common, protobuf, or the go.mod go line — keeping the plugin loadable. Use for any upgrade or downgrade of those pins, or after go get / go mod tidy changes go.mod.
---

# Change a Nakama pin

A Go plugin loads only if it was built with the same Go version and the same versions of shared packages as the Nakama binary. Every pin moves together.

## Steps

1. **Pick the Nakama release** and find what it was built with. The release's `go.mod` in heroiclabs/nakama at that tag lists `github.com/heroiclabs/nakama-common` and `google.golang.org/protobuf`, and the Go version comes from the `heroiclabs/nakama-pluginbuilder:<release>` image. Check the Nakama changelog for runtime changes between the old and new release.
2. **Update both `FROM` lines** in the `Dockerfile` to the same release.
3. **Update dependencies** to exactly the release's versions:
   ```bash
   GOTOOLCHAIN=local go get github.com/heroiclabs/nakama-common@<version> google.golang.org/protobuf@<version>
   GOTOOLCHAIN=local go mod tidy
   go mod vendor
   ```
4. **Check the `go` line in `go.mod`.** It must be no higher than the builder's Go version, but at least as high as the highest `go` line of any dependency (see `vendor/modules.txt`: `## explicit; go X`). Use the builder's version or lower. A newer host toolchain raises this line on its own, and that breaks the build with `go.mod requires go >= X (running go Y; GOTOOLCHAIN=local)`.
5. **Fix compile breaks.** Read the new vendored `runtime.go` for changed signatures, then run `make check`. If the Go version changed, update `go-version` in `.github/workflows/ci.yml` too.
6. **Update the core document's pinned versions table** (`context/core/nakama-go.md`) and any statement there that the new release changed.
7. **Report** what changed and that build and startup still need runtime verification. Offer `/nakama-verify` rather than running Docker yourself.

## Done means

- [ ] Both images use the same release.
- [ ] `nakama-common` and protobuf match that release's `go.mod`.
- [ ] The `go` line ≤ the builder's Go version.
- [ ] `vendor/` is refreshed.
- [ ] `make check` passes, and CI's Go version matches the builder.
- [ ] The core document's pins table is updated.
