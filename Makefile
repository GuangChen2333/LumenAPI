.PHONY: build test frontend clean

# 构建单个二进制:先构建前端,拷入后端的嵌入目录,再编译
build: frontend
	cd backend && go build -o ../bin/lumen ./cmd/lumen

frontend:
	cd frontend && npm ci && npm run build
	rm -rf backend/internal/web/dist/*
	cp -R frontend/dist/. backend/internal/web/dist/

test:
	cd backend && go vet ./... && go test ./...
	cd frontend && npm run typecheck

clean:
	rm -rf bin frontend/dist
	find backend/internal/web/dist -mindepth 1 ! -name .gitkeep -delete
