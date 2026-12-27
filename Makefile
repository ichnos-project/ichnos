.PHONY: build test fuzz lint

build:
	go build -o bin/ ./cmd/ichnos

test:
	go test -race ./...
	hack/check-pr-title-test.sh
	lab/gha/reduce-record-test.sh
	lab/record-test.sh

fuzz:
	go test -run '^$$' -fuzz '^FuzzReadArchive$$' -fuzztime 50000x ./internal/collect
	go test -run '^$$' -fuzz '^FuzzReadCompressed$$' -fuzztime 50000x ./internal/collect
	go test -run '^$$' -fuzz '^FuzzReadStatus$$' -fuzztime 50000x ./internal/collect
	go test -run '^$$' -fuzz '^FuzzDecodeRecord$$' -fuzztime 50000x ./internal/collect
	go test -run '^$$' -fuzz '^FuzzRedactText$$' -fuzztime 50000x ./internal/collect
	go test -run '^$$' -fuzz '^FuzzRedactOp$$' -fuzztime 50000x ./internal/collect
	go test -run '^$$' -fuzz '^FuzzKnownSet$$' -fuzztime 50000x ./internal/collect
	go test -run '^$$' -fuzz '^FuzzScrub$$' -fuzztime 50000x ./internal/collect
	go test -run '^$$' -fuzz '^FuzzCanonicalHash$$' -fuzztime 50000x ./internal/collect
	go test -run '^$$' -fuzz '^FuzzReadOp$$' -fuzztime 50000x ./internal/collect
	go test -run '^$$' -fuzz '^FuzzStringList$$' -fuzztime 50000x ./internal/collect
	go test -run '^$$' -fuzz '^FuzzSnapshot$$' -fuzztime 50000x ./internal/collect
	go test -run '^$$' -fuzz '^FuzzMaterialKeys$$' -fuzztime 50000x ./internal/collect
	go test -run '^$$' -fuzz '^FuzzReport$$' -fuzztime 50000x ./internal/explain
	go test -run '^$$' -fuzz '^FuzzMarkdown$$' -fuzztime 50000x ./internal/render
	go test -run '^$$' -fuzz '^FuzzJSON$$' -fuzztime 50000x ./internal/render
	go test -run '^$$' -fuzz '^FuzzFingerprintText$$' -fuzztime 50000x ./pkg/snapshot

lint:
	golangci-lint run ./...
