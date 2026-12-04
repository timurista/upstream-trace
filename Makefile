BIN := bin/upstream-trace

.PHONY: build test demo clean

build:
	go build -o $(BIN) ./cmd/upstream-trace

test:
	go vet ./...
	go test -race ./...

demo: build
	$(BIN) callers --service checkout examples/checkout-spans.ndjson
	$(BIN) blame --service checkout examples/checkout-spans.ndjson

clean:
	rm -rf bin
