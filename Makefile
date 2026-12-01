APP := tapo-power-alert
DIST := dist
GOFLAGS :=
LDFLAGS := -s -w

.PHONY: all build build-arm64 test clean run fmt vet

all: test build build-arm64

## Native binary for local testing (current GOOS/GOARCH)
build:
	mkdir -p $(DIST)
	CGO_ENABLED=0 go build $(GOFLAGS) -ldflags '$(LDFLAGS)' -o $(DIST)/$(APP) ./cmd/tapo-power-alert

## Fully static linux/arm64 binary for Termux on Galaxy S8 (and similar)
build-arm64:
	mkdir -p $(DIST)
	CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build $(GOFLAGS) -ldflags '$(LDFLAGS)' \
		-o $(DIST)/$(APP)-linux-arm64 ./cmd/tapo-power-alert
	@file $(DIST)/$(APP)-linux-arm64
	@echo "Built $(DIST)/$(APP)-linux-arm64"

test:
	go test ./...

fmt:
	go fmt ./...

vet:
	go vet ./...

run: build
	./$(DIST)/$(APP) -env-file .env

clean:
	rm -rf $(DIST)/$(APP) $(DIST)/$(APP)-linux-arm64
