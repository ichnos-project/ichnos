.PHONY: build build-platforms test test-go test-scripts fuzz fuzz-collect fuzz-rest lint vuln

build:
	go build -o bin/ ./cmd/ichnos

# The platforms of .goreleaser.yaml.
build-platforms:
	set -e; for os in linux darwin windows; do for arch in amd64 arm64; do \
		CGO_ENABLED=0 GOOS=$$os GOARCH=$$arch go build -o /dev/null ./cmd/ichnos; \
	done; done

test: test-go test-scripts

test-go:
	go test -race ./...

test-scripts:
	hack/check-pr-title-test.sh
	hack/publish-release-test.sh
	lab/gha/reduce-record-test.sh
	lab/record-test.sh

fuzz: fuzz-collect fuzz-rest

fuzz-collect:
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

fuzz-rest:
	go test -run '^$$' -fuzz '^FuzzReadDiff$$' -fuzztime 50000x ./internal/gitdiff
	go test -run '^$$' -fuzz '^FuzzAddFiles$$' -fuzztime 50000x ./internal/compare
	go test -run '^$$' -fuzz '^FuzzReport$$' -fuzztime 50000x ./internal/explain
	go test -run '^$$' -fuzz '^FuzzMarkdown$$' -fuzztime 50000x ./internal/render
	go test -run '^$$' -fuzz '^FuzzJSON$$' -fuzztime 50000x ./internal/render
	go test -run '^$$' -fuzz '^FuzzFingerprintText$$' -fuzztime 50000x ./pkg/snapshot

lint:
	golangci-lint run ./...

vuln:
	go run golang.org/x/vuln/cmd/govulncheck@v1.11.0 ./...
