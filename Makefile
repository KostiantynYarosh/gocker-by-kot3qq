# Makefile for wingocker
# Run from Git Bash / MSYS2 on Windows.
#
# Typical workflow:
#   make installer     ← builds everything and produces one distributable .exe
#   make dev           ← quick build of daemon + CLI for local testing

BIN_DIR  := bin
EMBED_DIR := cmd/wingocker-installer/embedded

# Output binaries
DAEMON_BIN    := $(BIN_DIR)/wingockerd.exe
CLI_BIN       := $(BIN_DIR)/wingocker.exe
AGENT_BIN     := $(BIN_DIR)/wingocker-agent
INSTALLER_BIN := $(BIN_DIR)/wingocker-installer.exe

.PHONY: all installer dev daemon cli agent clean test vet fmt tidy

## installer: Build the single distributable installer (runs full pipeline)
installer: daemon cli agent
	@echo "Copying binaries into embedded directory..."
	@mkdir -p $(EMBED_DIR)
	cp $(DAEMON_BIN) $(EMBED_DIR)/wingockerd.exe
	cp $(CLI_BIN)    $(EMBED_DIR)/wingocker.exe
	cp $(AGENT_BIN)  $(EMBED_DIR)/wingocker-agent
	@echo "Building wingocker-installer.exe..."
	go build -ldflags="-s -w" -o $(INSTALLER_BIN) ./cmd/wingocker-installer
	@echo ""
	@echo "Done: $(INSTALLER_BIN)"
	@echo "Distribute this single file to users."

## dev: Quick build of daemon + CLI for local development (no installer)
dev: daemon cli

## daemon: Build wingockerd.exe
daemon:
	@mkdir -p $(BIN_DIR)
	go build -ldflags="-s -w" -o $(DAEMON_BIN) ./cmd/wingockerd

## cli: Build wingocker.exe
cli:
	@mkdir -p $(BIN_DIR)
	go build -ldflags="-s -w" -o $(CLI_BIN) ./cmd/wingocker

## agent: Cross-compile wingocker-agent for Linux/amd64
agent:
	@mkdir -p $(BIN_DIR)
	GOOS=linux GOARCH=amd64 CGO_ENABLED=0 \
		go build -ldflags="-s -w" -o $(AGENT_BIN) ./cmd/wingocker-agent

## test: Run tests
test:
	go test ./pkg/types/... ./pkg/storage/... ./internal/...

## vet: Run go vet
vet:
	go vet ./...

## fmt: Format source
fmt:
	gofmt -w .

## tidy: Tidy go.mod
tidy:
	go mod tidy

## clean: Remove build artefacts
clean:
	rm -rf $(BIN_DIR)
	rm -f $(EMBED_DIR)/wingockerd.exe $(EMBED_DIR)/wingocker.exe $(EMBED_DIR)/wingocker-agent

## help: List targets
help:
	@grep -E '^## ' Makefile | sed 's/## //'
