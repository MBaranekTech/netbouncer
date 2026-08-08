BINARY := netbouncer-api
PKG    := ./...

.PHONY: all tidy build run test lint vet fmt docker clean

all: build

tidy:
	go mod tidy

build:
	go build -o bin/$(BINARY) ./cmd/netbouncer-api

run:
	go run ./cmd/netbouncer-api

test:
	go test $(PKG) -race -cover

vet:
	go vet $(PKG)

fmt:
	gofmt -s -w .

lint:
	golangci-lint run

docker:
	docker build -t $(BINARY):dev .

clean:
	rm -rf bin
