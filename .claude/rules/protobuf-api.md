---
paths:
  - "api/**"
---

# Protobuf payload definitions

- `*.pb.go` files are generated. Edit the `.proto` file, then run `go generate ./api`.
- Generation needs `protoc` and `protoc-gen-go` v1.36.12 on PATH. Neither is installed by default. From the module root, `go install google.golang.org/protobuf/cmd/protoc-gen-go` installs the version `tools.go` and `go.mod` pin. If `protoc` is missing, tell the user instead of hand-writing generated code.
- Messages and enums are a wire contract with clients. Add fields with new numbers. Never renumber or reuse a removed field's number (mark it `reserved`).
- Go handlers encode these messages with `protojson` (see `match_rpc.go`). Keep the marshal options shared from `InitModule`.
