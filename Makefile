# Checks that need no Docker. `make check` is the gate before a change is done.
export GOFLAGS := -mod=vendor
export GOTOOLCHAIN := local

.PHONY: check fmt vet lint test

check: fmt vet lint test

fmt:
	@out=$$(gofmt -l $$(git ls-files '*.go' | grep -v '^vendor/')); \
	if [ -n "$$out" ]; then echo "gofmt needed:"; echo "$$out"; exit 1; fi

vet:
	go vet ./...

lint:
	golangci-lint run ./...

test:
	go test ./...
