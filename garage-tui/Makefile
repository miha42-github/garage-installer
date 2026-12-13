# Mirrors deno.json's task names (compile / compile-linux / compile-macos /
# compile-windows / build-all / test) one level up, so the two tools in
# this repo are driven the same way even though they're different
# toolchains — see docs/plans/PHASE_1_GARAGE_INSTALLER.md §6.

BINARY  := garage-tui
DIST    := dist

.PHONY: build build-linux build-linux-arm64 build-macos build-macos-arm64 build-windows build-all test vet fmt clean

build:
	go build -o $(BINARY) .

build-linux:
	GOOS=linux GOARCH=amd64 go build -o $(DIST)/$(BINARY)-linux-x64 .

build-linux-arm64:
	GOOS=linux GOARCH=arm64 go build -o $(DIST)/$(BINARY)-linux-arm64 .

build-macos:
	GOOS=darwin GOARCH=amd64 go build -o $(DIST)/$(BINARY)-macos-x64 .

build-macos-arm64:
	GOOS=darwin GOARCH=arm64 go build -o $(DIST)/$(BINARY)-macos-arm64 .

build-windows:
	GOOS=windows GOARCH=amd64 go build -o $(DIST)/$(BINARY)-windows-x64.exe .

build-all: build-linux build-linux-arm64 build-macos build-macos-arm64 build-windows

test:
	go test ./... -race

vet:
	go vet ./...

fmt:
	gofmt -l .

clean:
	rm -f $(BINARY)
	rm -rf $(DIST)
