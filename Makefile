# Run `make check` before a PR, plus `make e2e` when it touches the UI.
# CI runs these same targets (.github/workflows/ci.yml), so keep commands
# and tool versions here rather than in the workflow.

STATICCHECK = go run honnef.co/go/tools/cmd/staticcheck@v0.8.2
GOVULNCHECK = go run golang.org/x/vuln/cmd/govulncheck@v1.9.0

# The driver's SQLite is C translated to Go (go-sqlite3-wasm): -race would
# instrument every memory access inside SQLite and make the tests ~7x
# slower. Our code and the driver's Go wrapper stay instrumented.
RACE = -race -gcflags='github.com/ncruces/go-sqlite3-wasm/...=-race=false'

.PHONY: check lint test vuln e2e e2e-lint e2e-vuln e2e-test chrome

# The app module: what CI's test job runs.
check: lint test vuln

lint:
	test -z "$$(gofmt -l . | tee /dev/stderr)"
	go mod tidy -diff
	go vet ./...
	$(STATICCHECK) ./...

test:
	go test $(RACE) ./...

vuln:
	$(GOVULNCHECK) ./...

# The browser tests (e2e/, its own module): what CI's e2e job runs.
e2e: e2e-lint e2e-vuln e2e-test

e2e-lint:
	cd e2e && go mod tidy -diff
	cd e2e && go vet ./...
	cd e2e && $(STATICCHECK) ./...

e2e-vuln:
	cd e2e && $(GOVULNCHECK) ./...

# -count=1: the tests build the app in a subprocess, which Go's test cache
# doesn't track, so a cached pass could hide a change to the app.
e2e-test: chrome
	cd e2e && go test -count=1 ./...

# The pinned Chrome the e2e tests use; does nothing once it's downloaded.
chrome:
	sh e2e/getchrome.sh
