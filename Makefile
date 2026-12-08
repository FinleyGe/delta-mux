VERSION ?= 0.1.0
GOCACHE ?= /tmp/go-build
INSTALL_DIR ?= $(HOME)/.local/bin

.PHONY: build test vet install clean

build:
	GOCACHE=$(GOCACHE) go build -ldflags "-X main.version=$(VERSION)" -o ./bin/delta-mux ./cmd/delta-mux

test:
	GOCACHE=$(GOCACHE) go test -race -count=1 ./...

vet:
	GOCACHE=$(GOCACHE) go vet ./...

install: build
	mkdir -p $(INSTALL_DIR)
	cp ./bin/delta-mux $(INSTALL_DIR)/delta-mux.tmp
	chmod +x $(INSTALL_DIR)/delta-mux.tmp
	mv -f $(INSTALL_DIR)/delta-mux.tmp $(INSTALL_DIR)/delta-mux

clean:
	rm -rf ./bin
