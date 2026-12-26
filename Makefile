BINARY := bin/levo
GO_FILES := $(shell find cmd internal -name '*.go' -not -name '*_test.go')
VERSION ?= 0.1.0
TAG := v$(VERSION)
DIST := dist

.PHONY: all run build test integTest check validate vet fmt fmt-check release dist publish snapshot install site site-build desktop-sidecar desktop-run desktop desktop-test desktop-build clean

all: build

bin:
	mkdir -p bin

$(BINARY): $(GO_FILES) | bin
	go build -o $(BINARY) ./cmd/levo

build: $(BINARY)

run: build
	./$(BINARY)

test:
	go test ./...

integTest:
	go test -race -tags=integration ./...

fmt:
	gofmt -w cmd internal

fmt-check:
	@out=$$(gofmt -l cmd internal); \
	if [ -n "$$out" ]; then echo "gofmt needed:"; echo "$$out"; exit 1; fi

vet:
	go vet ./...

validate:
	ascii validate ascii

check: fmt-check vet test integTest validate

release: test build

dist:
	rm -rf $(DIST)
	mkdir -p $(DIST)/stage
	for os in darwin linux; do \
	  for arch in amd64 arm64; do \
	    GOOS=$$os GOARCH=$$arch CGO_ENABLED=0 go build -trimpath \
	      -o $(DIST)/stage/levo \
	      -ldflags "-s -w -X main.version=$(VERSION)" \
	      ./cmd/levo || exit 1; \
	    tar -C $(DIST)/stage -czf $(DIST)/levo-$(TAG)-$$os-$$arch.tar.gz levo || exit 1; \
	  done; \
	done
	rm -rf $(DIST)/stage
	cd $(DIST) && if command -v sha256sum >/dev/null 2>&1; then sha256sum *.tar.gz > checksums.txt; else shasum -a 256 *.tar.gz > checksums.txt; fi

publish: check release
	@set -eu; \
	[ -z "$$(git status --porcelain)" ] || { echo "working tree must be clean" >&2; exit 1; }; \
	latest=$$(git tag --list 'v[0-9]*' --sort=-version:refname | head -n 1); \
	[ -n "$$latest" ] || { echo "no existing version tag found" >&2; exit 1; }; \
	version=$${latest#v}; \
	major=$${version%%.*}; rest=$${version#*.}; minor=$${rest%%.*}; patch=$${rest#*.}; \
	case "$$major.$$minor.$$patch" in *[!0-9.]*) echo "latest tag is not semantic versioning: $$latest" >&2; exit 1 ;; esac; \
	tag="v$$major.$$((minor + 1)).0"; \
	git tag "$$tag"; \
	git push origin "$$tag"; \
	echo "Published tag $$tag; GoReleaser builds the release from it"

snapshot:
	goreleaser release --snapshot --clean

install: build
	mkdir -p $(BINDIR_DIR)
	install -m 0755 $(BINARY) $(BINDIR_DIR)/levo

BINDIR_DIR ?= /usr/local/bin

site-build:
	rm -rf _site
	mkdir -p _site
	cp -R site/. _site/

site: site-build
	python3 -m http.server 8080 --directory _site

clean:
	rm -rf bin $(DIST) _site

desktop-sidecar:
	./desktop/scripts/build-sidecar.sh

desktop-test:
	cd desktop && npm ci && npm test

desktop-build:
	cd desktop && npm ci && npm run build

# Build the bundled Go sidecar and open the native Tauri window.
desktop-run: desktop-sidecar
	@if [ ! -d desktop/node_modules ]; then echo "installing desktop dependencies..."; (cd desktop && npm install); fi
	@if command -v cargo-tauri >/dev/null 2>&1; then \
	  (cd desktop && cargo tauri dev); \
	elif [ -x desktop/node_modules/.bin/tauri ]; then \
	  (cd desktop && ./node_modules/.bin/tauri dev); \
	else \
	  echo "Tauri CLI not found. Install it with: cargo install tauri-cli --version \"^2\""; \
	  echo "Then run 'make desktop-run' again."; \
	  exit 1; \
	fi

desktop: desktop-run
