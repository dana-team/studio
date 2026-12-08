GO_PKGS := ./cmd/... ./internal/... ./schema/...

.PHONY: test-go vet fmt-check build

test-go:
	go test -race $(GO_PKGS)

vet:
	go vet $(GO_PKGS)

fmt-check:
	@test -z "$$(gofmt -l cmd internal schema)" || (gofmt -l cmd internal schema; exit 1)

build:
	CGO_ENABLED=0 go build -o bin/studio ./cmd/studio
