BINARY := host-control

.PHONY: build test run vendor clean

build:
	mkdir -p bin
	go build -o bin/$(BINARY) ./cmd/host-control
	go build -o bin/host-control-power ./cmd/host-control-power

test:
	gofmt -w .
	go test ./...
	go vet ./...

run:
	go run ./cmd/host-control -config config/config.dev.json

vendor:
	sh scripts/vendor-bootstrap.sh

clean:
	rm -rf bin
