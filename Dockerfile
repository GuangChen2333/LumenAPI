FROM node:26-alpine AS web
WORKDIR /src/frontend
COPY frontend/package*.json ./
RUN npm ci
COPY frontend/ ./
RUN npm run build

FROM golang:1.27-alpine AS server
WORKDIR /src/backend
COPY backend/go.mod backend/go.sum ./
RUN go mod download
COPY backend/ ./
COPY --from=web /src/frontend/dist ./internal/web/dist
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/lumen ./cmd/lumen

FROM alpine:3.22
RUN apk add --no-cache ca-certificates tzdata
COPY --from=server /out/lumen /usr/local/bin/lumen
EXPOSE 8080
ENTRYPOINT ["lumen"]
