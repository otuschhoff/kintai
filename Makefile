VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo 0.1.0-dev)
LDFLAGS := -s -w -X main.version=$(VERSION)

.PHONY: all vet test lint fmt build build-linux build-windows check-all clean

all: vet test build-linux

vet:
	go vet ./...

test:
	go test -race -shuffle=on ./...

lint:
	golangci-lint run --allow-parallel-runners ./...

fmt:
	gofmt -s -w .

build: build-linux build-windows

build-linux:
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags "$(LDFLAGS)" -o bin/kintai ./cmd/kintai

build-windows:
	CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -trimpath -ldflags "$(LDFLAGS)" -o bin/kintai.exe ./cmd/kintai

check-all: vet test lint build-linux build-windows

clean:
	rm -rf bin/
