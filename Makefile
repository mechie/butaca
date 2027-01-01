# Run `make check` before a PR, plus `make e2e` when it touches the UI.
# CI runs these same targets (.github/workflows/ci.yml), so keep commands
# here rather than in the workflow.

# The tools' versions are in tools/go.mod (go get -tool there to bump one).
# `go tool` builds them with that module's Go and keeps the binaries.
TOOL = go tool -modfile=$(CURDIR)/tools/go.mod
STATICCHECK = $(TOOL) staticcheck
GOVULNCHECK = $(TOOL) govulncheck
ACTIONLINT = $(TOOL) actionlint
# In a module of its own: it needs older versions of what the others use.
GITLEAKS = go tool -modfile="$(CURDIR)/tools/gitleaks/go.mod" gitleaks
# Only the linters .golangci.yml names: what staticcheck and gosec miss.
GOLANGCI = $(TOOL) golangci-lint

# JUNIT=<file> also writes the run as a JUnit report (CI's test analytics).
GOTEST = $(if $(JUNIT),$(TOOL) gotestsum --format standard-quiet --junitfile $(JUNIT) --,go test)

# Rules off: G101 takes "pass" (a viewing pass) for a password, G104 flags
# deferred Closes and ResponseWriter writes, G304 any file opened by name
# (here, the operator's flags; G703 still traces request paths). Any other
# finding needs a "#nosec G### -- why" on its line.
# gosec walks every folder itself rather than following Go's ./..., so it
# skips dot folders as Go does (git worktrees under .claude/, say). It
# does scan e2e/, its own module, which e2e-lint leaves to it.
# -exclude-dir is a regexp matched anywhere in a folder's path, hence the
# anchor.
GOSEC = $(TOOL) gosec -quiet \
	-exclude-dir='(^|/)\.[^./]' \
	-exclude=G101,G104,G304 \
	-nosec-require-rules -nosec-require-justification

# The driver's SQLite is C translated to Go (go-sqlite3-wasm): -race would
# instrument every memory access inside SQLite and make the tests ~7x
# slower. x/image's scaler, likewise pure pixel loops, is most of the
# covers and demo tests' time. Our code and the driver's Go wrapper stay
# instrumented. Not the standard library's image codecs: their lazily
# built tables then show up as false races.
RACE = -race -gcflags='github.com/ncruces/go-sqlite3-wasm/...=-race=false' \
	-gcflags='golang.org/x/image/...=-race=false'
# What those packages allocate small, Go doesn't tell the race detector is
# new unless this is off, and memory another test had looks like a race.
RACE_ENV = GOEXPERIMENT=nosizespecializedmalloc

.PHONY: site site-test check lint test test-on vuln secrets e2e e2e-lint e2e-vuln e2e-test chrome qa demo cover jscover fuzz fuzz-targets mutate mutate-targets live dist release

# The app module: what CI's test job runs.
check: lint test vuln

# Fuzzing: every Fuzz* test in turn, for FUZZTIME each, or the one
# FUZZ names as its folder/name (internal/fuzzy/FuzzParse). Nightly,
# .github/workflows/fuzz.yml runs each target of fuzz-targets in its own
# job. make test already runs their seeds and every failing input saved
# under a package's testdata/fuzz/; commit those. Each input that reaches
# new code is made shorter in 20 tries at most: in the minute Go allows
# otherwise, a slow target does little else.
FUZZTIME ?= 1m
FUZZ ?=
export FUZZTIME FUZZ
fuzz-targets:
	@for dir in $$(grep -rl --include='*_test.go' '^func Fuzz' internal kit cmd | xargs -n1 dirname | sort -u); do \
		grep -ho '^func Fuzz[A-Za-z0-9_]*' $$dir/*_test.go | cut -c6- | sed "s|^|$$dir/|"; \
	done

fuzz:
	@targets="$$($(MAKE) -s fuzz-targets | grep -x -- "$${FUZZ:-.*}")" || { echo "no fuzz target is called $$FUZZ" >&2; exit 1; }; \
	for target in $$targets; do \
		echo "$$target"; \
		go test ./$$(dirname $$target) -run '^$$' -fuzz "^$$(basename $$target)$$" -fuzztime "$$FUZZTIME" -fuzzminimizetime 20x || exit 1; \
	done

# Mutation testing (gremlins): small changes (mutants) to the code of
# the packages MUTATE lists, each run against their tests. One the tests
# still pass with is a change no test notices: LIVED, with its line. Weekly,
# .github/workflows/mutation.yml runs each in its own job and only
# reports. Left out: internal/web, for its size, internal/i18n and the
# demo's packages, mostly text and data, and, only not added yet, the
# commands and the metadata providers' clients.
# Two skip their subpackages' files: covers its jpeg16, a fork of the
# standard library's decoder, and provider each provider's own client (the
# game stores' are listed on their own).
# internal/store is hours of work, so it's split by its files' first letter:
# <package>:<letters>, which between them go from a to z. The parts skip its
# subpackage too, a test helper.
# MUTATE_MEMORY ends a mutant that loops forever before it fills the
# machine, and MUTATE_WORKERS is how many run at once.
MUTATE_MEMORY ?= 1G
MUTATE_WORKERS ?= 2
MUTATE ?= internal/antennapod internal/covers internal/db internal/export internal/fuzzy \
	internal/health internal/jobs internal/match internal/mcp internal/pid internal/provider \
	$(addprefix internal/provider/,battlenet epic gog itch steam) \
	internal/rank internal/refresh internal/sharelink internal/steamsync \
	$(addprefix internal/store:,a-g h i-o p-r s t-z) \
	internal/storesync internal/storycard internal/titles internal/wrapbg \
	kit/markdown kit/mcp kit/oauth kit/remote
mutate-targets:
	@for target in $(MUTATE); do echo $$target; done

mutate:
	@for target in $(MUTATE); do \
		echo "$$target"; \
		case $$target in \
		internal/covers) skip='^jpeg16/' ;; \
		internal/provider) skip='^[a-z0-9]+/' ;; \
		*:*) skip="^[^$${target#*:}]|/" ;; \
		*) skip='' ;; \
		esac; \
		$(TOOL) gremlins unleash --workers $(MUTATE_WORKERS) --test-selection --map-workers $(MUTATE_WORKERS) \
			--test-memory-limit $(MUTATE_MEMORY) --output-statuses le $${skip:+-E "$$skip"} ./$${target%%:*} || exit 1; \
	done

# No tracked file over 1 MB: a build output or dump swept in with the
# sources (the largest real one is about 100 KB). gofmt takes the files
# git knows or would add: given a folder, it goes into the worktrees under
# .claude/ too.
lint:
	test -z "$$(git ls-files -z | xargs -0 du -k | awk '$$1 > 1024' | tee /dev/stderr)"
	test -z "$$(git ls-files -z --cached --others --exclude-standard '*.go' | xargs -0 gofmt -l | tee /dev/stderr)"
	go mod tidy -diff
	cd tools && go mod tidy -diff
	cd tools/gitleaks && go mod tidy -diff
	go vet ./...
	GOOS=js GOARCH=wasm go vet ./cmd/butaca-wasm
	$(STATICCHECK) ./...
	$(GOSEC) ./...
	$(GOLANGCI) run ./...
	$(ACTIONLINT)

test:
	$(RACE_ENV) $(GOTEST) $(RACE) ./...

# The tests with Go's clock on another DAY, anything GNU date takes: what
# passes today and won't then. Weekly, .github/workflows/onday.yml runs next
# 1 January and a year from now. -count=1: Go's test cache doesn't know
# the day, and would repeat an old pass.
DAY ?= 1 January next year
test-on:
	sh tools/onday.sh '$(DAY)' go test -count=1 ./...

vuln:
	$(GOVULNCHECK) ./...

# Looks for secrets in every commit, or in those after the commit SINCE.
# gitleaks passes on a range git refuses, so SINCE is checked first.
# --remerge-diff: git shows nothing for merges otherwise.
secrets:
	$(if $(SINCE),git rev-parse --verify "$(SINCE)^{commit}" >/dev/null)
	$(GITLEAKS) git --redact --no-banner --verbose --log-opts="--remerge-diff $(if $(SINCE),$(SINCE)..HEAD,--full-history --all)"

# The providers' real APIs (cmd/butaca/live_test.go), with their keys in
# the environment or the checkout's .env (a worktree reads the main
# checkout's); weekly in .github/workflows/live.yml.
LIVE_ENV = $(abspath $(firstword $(wildcard .env $(dir $(shell git rev-parse --path-format=absolute --git-common-dir 2>/dev/null)).env)))
live:
	$(if $(LIVE_ENV),set -a; . '$(LIVE_ENV)'; set +a;) \
	BUTACA_LIVE_STEAM_ID="$${BUTACA_LIVE_STEAM_ID:-$$STEAM_ID}" go test -tags live -count=1 -run TestLive -v ./cmd/butaca

# Release binaries for the image's platforms, archived with their
# checksums into dist/: what CI attaches to a v* tag's release.
VERSION ?= dev
dist:
	rm -rf dist && mkdir dist
	for p in linux/amd64 linux/arm64; do \
		dir=butaca_$(VERSION)_$$(echo $$p | tr / _); \
		CGO_ENABLED=0 GOOS=$${p%/*} GOARCH=$${p#*/} go build -trimpath \
			-ldflags='-s -w -X main.version=$(VERSION)' -o dist/$$dir/butaca ./cmd/butaca || exit 1; \
		cp LICENSE README.md dist/$$dir/; \
		tar -C dist -czf dist/$$dir.tar.gz $$dir || exit 1; \
	done
	cd dist && sha256sum *.tar.gz > SHA256SUMS

# Cuts release V=<x.y.z> from a green branch: bumps the examples in a PR,
# merges it and pushes the tag CI publishes (tools/release.sh;
# docs/development.md, "Releasing"). FROM=, DRY_RUN=1 and YES=1 pass through.
release:
	sh tools/release.sh '$(V)'

# The demo site (site/, internal/demosite): the app built for the browser,
# run by a service worker on the demo library, into _site/ for GitHub
# Pages. site-test drives it in Chrome (make chrome).
site:
	rm -rf _site
	GOOS=js GOARCH=wasm go build -trimpath -ldflags='-s -w -X main.version=$(VERSION)' \
		-o _site/demo/butaca.wasm ./cmd/butaca-wasm
	cp "$$(go env GOROOT)/lib/wasm/wasm_exec.js" _site/demo/
	go run ./cmd/butaca-demo -site _site

site-test: chrome site
	cd e2e && go test -tags site -count=1 ./site

# The browser tests (e2e/, its own module): what CI's e2e job runs.
e2e: e2e-lint e2e-vuln e2e-test

e2e-lint:
	cd e2e && go mod tidy -diff
	cd e2e && go vet ./...
	cd e2e && $(STATICCHECK) ./...
	cd e2e && $(GOLANGCI) run ./...

e2e-vuln:
	cd e2e && $(GOVULNCHECK) ./...

# -count=1: the tests build the app in a subprocess, which Go's test cache
# doesn't track, so a cached pass could hide a change to the app.
# -parallel 8: the tests spend much of their time waiting on Chrome and
# the app, so twice as many as CI's cores keep them busy.
e2e-test: chrome
	cd e2e && $(GOTEST) -count=1 -parallel 8 ./...

# The pinned Chrome the e2e tests use; does nothing once it's downloaded.
chrome:
	sh e2e/getchrome.sh

# Coverage of the unit tests and the browser tests together, which the
# unit tests' own numbers miss: e2e drives handlers no unit test calls.
# Writes COVER/index.html (open it), COVER/profile.txt and prints each
# package's share; the tests' output goes to COVER/*.log, shown
# when they fail. A map of what nothing runs, not a target to chase.
# COVER may be given relative: the tests run in other folders, so it's
# made absolute (not with abspath, which splits a path with spaces). It may
# name a folder with other things in it, so only the folders made here are
# deleted.
COVER ?= coverage
override COVER := $(if $(filter /%,$(firstword $(COVER))),$(COVER),$(CURDIR)/$(or $(COVER),coverage))
cover: chrome
	rm -rf "$(COVER)/unit-data" "$(COVER)/e2e-data" && mkdir -p "$(COVER)/unit-data" "$(COVER)/e2e-data"
	go test -count=1 -cover -coverpkg=./... ./... -args -test.gocoverdir="$(COVER)/unit-data" > "$(COVER)/unit.log" 2>&1 || { cat "$(COVER)/unit.log"; exit 1; }
	cd e2e && BUTACA_E2E_COVERDIR="$(COVER)/e2e-data" go test -count=1 ./... > "$(COVER)/e2e.log" 2>&1 || { cat "$(COVER)/e2e.log"; exit 1; }
	for d in unit-data e2e-data; do ls "$(COVER)/$$d"/covcounters.* >/dev/null || { echo "no coverage in $$d" >&2; exit 1; }; done
	go tool covdata textfmt -i="$(COVER)/unit-data,$(COVER)/e2e-data" -o "$(COVER)/profile.txt"
	go tool cover -html="$(COVER)/profile.txt" -o "$(COVER)/index.html"
	@awk -f e2e/coverpkgs.awk "$(COVER)/profile.txt" | sort -n
	@go tool cover -func="$(COVER)/profile.txt" | tail -1

# Which lines of the app's scripts the browser tests run: writes
# COVER/js/index.html (open it), js.lcov (per test) and summary.txt,
# printed at the end.
JSCOVER = $(COVER)/js
jscover: chrome
	rm -rf "$(JSCOVER)" && mkdir -p "$(JSCOVER)"
	cd e2e && BUTACA_E2E_JSCOVER="$(JSCOVER)" go test -count=1 ./... > "$(JSCOVER)/e2e.log" 2>&1 || { cat "$(JSCOVER)/e2e.log"; exit 1; }
	@cat "$(JSCOVER)/summary.txt"

# Visual review: the e2e tour (e2e/tour_test.go) on the demo library,
# saving screenshots of every page in each setup, and report.txt (small
# tap targets and the rest), to QA_SHOTS, even when the tour fails.
QA_SHOTS ?= $(CURDIR)/qa-shots
qa: chrome
	rm -f "$(QA_SHOTS)"/*.png "$(QA_SHOTS)/report.txt"
	cd e2e && BUTACA_QA_SHOTS="$(QA_SHOTS)" go test -count=1 -run '^TestTour' ./...

# Try the app on the demo library (internal/demo) in a scratch folder, at
# http://127.0.0.1:8080. A clean environment: no provider keys, and the
# keyless providers point at a closed port. Remote MCP is on (Settings
# lists the demo's connections and makes tokens) on a socket in the
# folder: curl --unix-socket reaches it. Ctrl-C stops it and deletes the
# folder. `make demo LONG=1` makes every name, title and note long.
demo:
	@dir=$$(mktemp -d) && mkdir $$dir/data $$dir/backups && \
	go build -o $$dir/butaca ./cmd/butaca && go build -o $$dir/butaca-demo ./cmd/butaca-demo && \
	$$dir/butaca-demo -db $$dir/data/butaca.db $(if $(LONG),-long) && \
	{ env -i PATH="$$PATH" HOME="$$HOME" BUTACA_ADDR=127.0.0.1:8081 BUTACA_DATA_DIR=$$dir/data \
		BUTACA_BACKUP_DIR=$$dir/backups BUTACA_ALLOWED_LOGINS=demo@example.com \
		BUTACA_MCP_ADDR=unix:$$dir/mcp.sock BUTACA_MCP_URL=https://butaca-mcp.example.ts.net \
		BUTACA_APP_URL=https://butaca.example.ts.net \
		BUTACA_OPENLIBRARY_API_BASE=http://127.0.0.1:9 BUTACA_ANILIST_API_BASE=http://127.0.0.1:9 \
		BUTACA_WIKIDATA_API_BASE=http://127.0.0.1:9 BUTACA_DEMO_STORES=1 \
		$$dir/butaca serve & } && app=$$! && \
	trap "kill $$app 2>/dev/null; rm -rf $$dir" EXIT INT TERM && \
	sleep 1 && $$dir/butaca-demo -proxy 127.0.0.1:8080 -to 127.0.0.1:8081
