default: build

build:
	go build ./...

test:
	go test ./... -v

# Acceptance tests need a running ydbcp (see docker-compose.yaml in the ydbcp repo).
testacc:
	TF_ACC=1 go test ./internal/provider/ -v -timeout 120m

fmt:
	gofmt -s -w .

.PHONY: default build test testacc fmt
