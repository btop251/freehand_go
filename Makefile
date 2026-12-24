.PHONY: build fmt-check vet test race check smoke bench

build:
	CGO_ENABLED=0 go build -trimpath -buildvcs=false -ldflags="-s -w" -o go_freehand .

fmt-check:
	@files=$$(gofmt -l *.go internal) || exit 1; \
	if [ -n "$$files" ]; then printf 'Run gofmt on:\n%s\n' "$$files"; exit 1; fi

vet:
	go vet ./...

test:
	go test -count=1 ./...

race:
	go test -count=1 -race ./...

check: fmt-check vet test race

smoke: build
	@set -eu; dir=$$(mktemp -d); trap 'rm -rf "$$dir"' EXIT; \
	for mode in append edit; do \
		XDG_CONFIG_HOME="$$dir" ./go_freehand demo --home "$$dir" --memory "$$mode" > "$$dir/answer"; \
		grep -Fx '求和结果为 500500' "$$dir/answer"; \
	done

bench:
	go test -bench=SessionList -benchmem -run '^$$' ./internal/harness
