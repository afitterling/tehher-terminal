BINARY := termctl-agent
PKG    := ./cmd/termctl-agent

.PHONY: build run mac-arm mac-intel linux-arm linux-amd dist clean

build:
	go build -o $(BINARY) $(PKG)

run: build
	./$(BINARY)

# Cross-compile for the machines you want to control.
mac-arm:
	GOOS=darwin  GOARCH=arm64 go build -o dist/$(BINARY)-darwin-arm64  $(PKG)
mac-intel:
	GOOS=darwin  GOARCH=amd64 go build -o dist/$(BINARY)-darwin-amd64  $(PKG)
linux-arm:
	GOOS=linux   GOARCH=arm64 go build -o dist/$(BINARY)-linux-arm64   $(PKG)
linux-amd:
	GOOS=linux   GOARCH=amd64 go build -o dist/$(BINARY)-linux-amd64   $(PKG)

dist: mac-arm mac-intel linux-arm linux-amd
	@echo "built binaries in ./dist"

clean:
	rm -rf $(BINARY) dist
