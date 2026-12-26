BINARY := bin/levo
VERSION ?= 0.1.0
TAG := v$(VERSION)
DIST := dist

# Match cgo objects and the Go linker's minimum macOS version so ld does not
# warn that objects were built for a newer macOS than the binary links for.
ifeq ($(shell uname -s),Darwin)
MACOSX_DEPLOYMENT_TARGET ?= 13.0
DESKTOP_ENV = MACOSX_DEPLOYMENT_TARGET=$(MACOSX_DEPLOYMENT_TARGET) CGO_CFLAGS="-mmacosx-version-min=$(MACOSX_DEPLOYMENT_TARGET)" CGO_LDFLAGS="-mmacosx-version-min=$(MACOSX_DEPLOYMENT_TARGET)"
endif

.PHONY: all build run test integTest check validate vet fmt fmt-check release dist publish snapshot install site site-build clean

all: build

bin:
	mkdir -p bin

# Build the web shell, embed it, and compile the single Wails app binary.
# Build deps: macOS needs Xcode CLT; Linux needs libgtk-3-dev and libwebkit2gtk-4.1-dev.
build: | bin
	cd desktop && ([ -d node_modules ] || npm ci) && npm run build
	rm -rf internal/surfaces/desktopui/dist
	cp -R desktop/dist internal/surfaces/desktopui/dist
	$(DESKTOP_ENV) CGO_ENABLED=1 go build -tags "production desktop private_mac_apis" -o $(BINARY) ./cmd/levo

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
	rm -rf bin $(DIST) _site internal/surfaces/desktopui/dist desktop/dist
