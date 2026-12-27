BIN ?= bin
# An uncommitted build carries its build time: the daemon restarts only on a new version, so two builds of one dirty
# tree must differ.
VERSION ?= $(shell git describe --always --dirty=-dirty.$(shell date +%Y%m%d%H%M%S) 2>/dev/null || echo dev)
LDFLAGS = -ldflags "-X github.com/CodingNinja/swairm/internal/app.Version=$(VERSION)"

.PHONY: build check test pkg release deploy

# The tests' deadline is there to catch a hang, so it is well above the time they take on a busy machine. Go's own
# ten minutes is not: they take seven on a quiet machine and over nine on a busy one.
TEST = go test -timeout 20m ./...

build:
	go build $(LDFLAGS) -o $(BIN)/swairm-dev ./cmd/swairm

check:
	@test -z "$$(gofmt -l cmd internal)" || { gofmt -l cmd internal; echo "gofmt: files need formatting"; exit 1; }
	go vet ./...
	$(TEST)
	GOOS=linux go build ./...
	GOOS=windows go build ./...

test:
	$(TEST)

# The macOS installer: a universal binary in /usr/local/bin, then `swairm install` for the logged-in user
# (Claude Code skill + launchd daemon). Unsigned until signing credentials exist.
pkg:
	rm -rf dist/root && mkdir -p dist/root/usr/local/bin
	GOOS=darwin GOARCH=arm64 go build $(LDFLAGS) -o dist/swairm-arm64 ./cmd/swairm
	GOOS=darwin GOARCH=amd64 go build $(LDFLAGS) -o dist/swairm-amd64 ./cmd/swairm
	lipo -create -output dist/root/usr/local/bin/swairm dist/swairm-arm64 dist/swairm-amd64
	pkgbuild --root dist/root --scripts packaging/scripts --identifier com.swairm.pkg --version $(VERSION) --install-location / dist/swairm.pkg

# The release assets (the GitHub release workflow runs this on macOS): the .pkg, archives per platform, checksums.
release: pkg
	cp dist/swairm.pkg dist/swairm-macos.pkg
	tar -czf dist/swairm-darwin-universal.tar.gz -C dist/root/usr/local/bin swairm
	for a in amd64 arm64; do \
		mkdir -p dist/linux-$$a && GOOS=linux GOARCH=$$a CGO_ENABLED=0 go build $(LDFLAGS) -o dist/linux-$$a/swairm ./cmd/swairm && \
		tar -czf dist/swairm-linux-$$a.tar.gz -C dist/linux-$$a swairm || exit 1; \
	done
	mkdir -p dist/windows-amd64 && GOOS=windows GOARCH=amd64 go build $(LDFLAGS) -o dist/windows-amd64/swairm.exe ./cmd/swairm
	cd dist/windows-amd64 && zip -q ../swairm-windows-amd64.zip swairm.exe
	cd dist && shasum -a 256 swairm-macos.pkg swairm-*.tar.gz swairm-*.zip > SHA256SUMS

# SIGN is the code-signing identity for deploy: the machine's first valid one (a Developer ID or Apple Development
# certificate), or `make deploy SIGN=-` for none. macOS stores privacy answers (Downloads, Photos, ...) against a
# binary's signature, and asks again on every rebuild of an unsigned one; agents' test browsers trigger those asks.
SIGN ?= $(shell security find-identity -v -p codesigning 2>/dev/null | grep -m1 -o '[0-9A-F]\{40\}')

# Ship to this machine: the binary the daemon and every agent use. The next swairm command restarts the daemon.
deploy:
	go build $(LDFLAGS) -o $(BIN)/swairm ./cmd/swairm
	@if [ -n "$(SIGN)" ] && [ "$(SIGN)" != "-" ]; then codesign --force -s "$(SIGN)" -i com.swairm.swairm $(BIN)/swairm; \
	else echo "WARN deploy: no code-signing identity; macOS will ask for folder access again after each rebuild"; fi
	cp $(BIN)/swairm $(HOME)/bin/swairm.new && mv -f $(HOME)/bin/swairm.new $(HOME)/bin/swairm
	$(HOME)/bin/swairm doctor --fix
