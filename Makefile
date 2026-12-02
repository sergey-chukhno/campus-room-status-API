.PHONY: build test race lint vuln up down

build:
	go build -o bin/campus-room-status ./cmd/server

test:
	go test -count=1 ./...

race:
	go test -race -count=1 ./...

lint:
	golangci-lint run ./...

vuln:
	govulncheck ./...

up:
	docker compose up -d postgres

down:
	docker compose down
