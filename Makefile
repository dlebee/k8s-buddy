# The version comes from git tags (v1.2.3 → 1.2.3); untagged builds get a describe string.
VERSION ?= $(shell git describe --tags --match 'v*' --always --dirty 2>/dev/null | sed 's/^v//' || echo dev)
# macOS bundle versions must be plain numbers, so drop any pre-release/describe suffix there.
PLIST_VERSION = $(shell echo '$(VERSION)' | sed -E 's/^([0-9]+\.[0-9]+(\.[0-9]+)?)([^0-9.].*)?$$/\1/; /^[0-9]+\.[0-9]+(\.[0-9]+)?$$/!s/.*/0.0.0/')
APP     := dist/k8s-buddy.app

# production leaves out Wails' developer tools; purego gives Linux its windows without a C compiler.
TAGS    := production
ifeq ($(shell uname -s),Linux)
TAGS    := purego,production
export CGO_ENABLED = 0
endif

.PHONY: build run dev headless app app-universal test vet clean

build:
	go build -tags $(TAGS) -ldflags "-X main.version=$(VERSION)" -o bin/k8s-buddy ./cmd/k8s-buddy

run: build
	./bin/k8s-buddy

# Live UI editing: serves internal/server/web from disk and reloads the window when a file changes.
# Quit the installed app first (only one instance runs at a time). Go changes still need a re-run.
dev: build
	K8S_BUDDY_WEB_DIR=$(CURDIR)/internal/server/web ./bin/k8s-buddy

headless: build
	./bin/k8s-buddy --headless

test:
	go test -tags $(TAGS) ./...

vet:
	go vet -tags $(TAGS) ./...

app: build
	rm -rf $(APP)
	mkdir -p $(APP)/Contents/MacOS $(APP)/Contents/Resources
	cp bin/k8s-buddy $(APP)/Contents/MacOS/k8s-buddy
	cp packaging/macos/AppIcon.icns $(APP)/Contents/Resources/AppIcon.icns
	sed 's/VERSION/$(PLIST_VERSION)/g' packaging/macos/Info.plist > $(APP)/Contents/Info.plist
	codesign --force --sign - $(APP)
	@echo "built $(APP) — open it with: open $(APP)"

# Universal (Apple Silicon + Intel) bundle, as published in releases.
app-universal:
	packaging/macos/build-app.sh $(VERSION) dist

clean:
	rm -rf bin dist
