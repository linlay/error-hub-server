SHELL := /bin/sh
WEB := error-hub-website
SERVER := error-hub-server
BIN := bin/error-hub
.PHONY: build frontend backend test smoke run check

build: backend

$(WEB)/node_modules/.error-hub-deps: $(WEB)/package-lock.json $(WEB)/package.json
	cd $(WEB) && npm ci --prefer-offline --no-fund --no-audit --registry=https://registry.npmjs.org
	touch $@

frontend: $(WEB)/node_modules/.error-hub-deps
	cd $(WEB) && npm run build -- --outDir ../$(SERVER)/ui/dist --emptyOutDir

backend: frontend
	mkdir -p bin
	cd $(SERVER) && go build -trimpath -tags embed_ui -o ../$(BIN) ./cmd/error-hub

test:
	cd $(SERVER) && go test -race ./... && go vet ./...

smoke: build
	cd $(WEB) && npm test

check: test smoke

run: build
	./$(BIN)
