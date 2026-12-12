GO ?= go
BIN ?= omnireview

.PHONY: all build web test vet fmt run-serve run-worker docker docker-up doctor clean

all: test build

# 构建面板 → internal/webui/dist（产物已提交，这一步只在改了前端时需要）
web:
	cd web && npm ci && npm run build

build:
	$(GO) build -trimpath -ldflags="-s -w" -o $(BIN) ./cmd/omnireview

test:
	$(GO) test ./...

vet:
	$(GO) vet ./...

fmt:
	gofmt -l -w .

# 本地开发：两个进程分别起（与容器内的拓扑一致）
dev-web:
	cd web && npm run dev

run-serve:
	$(GO) run ./cmd/omnireview serve

run-worker:
	$(GO) run ./cmd/omnireview worker

doctor:
	$(GO) run ./cmd/omnireview doctor

docker:
	docker build -t omnireview:0.1.0 --build-arg TARGETARCH=$$(uname -m | sed 's/x86_64/amd64/;s/aarch64/arm64/') .

docker-up:
	docker compose up -d --build

clean:
	rm -f $(BIN)
	rm -rf web/dist
