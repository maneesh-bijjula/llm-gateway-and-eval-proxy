FROM node:22-alpine AS web-builder
WORKDIR /src/web
COPY web/package.json web/package-lock.json* ./
RUN if [ -f package-lock.json ]; then npm ci; else npm install; fi
COPY web/ ./
RUN npm run typecheck && npm run build

FROM golang:1.24-alpine AS go-builder
WORKDIR /src
COPY go.mod ./
COPY cmd/ ./cmd/
COPY internal/ ./internal/
RUN CGO_ENABLED=0 GOOS=linux go build -ldflags="-s -w" -o /out/gateway ./cmd/gateway

FROM alpine:3.21
RUN apk add --no-cache ca-certificates wget
WORKDIR /app
COPY --from=go-builder /out/gateway /app/gateway
COPY --from=web-builder /src/web/dist /app/web/dist
RUN mkdir -p /app/data
EXPOSE 8088
ENV GATEWAY_PORT=8088
ENV GATEWAY_DATA_DIR=/app/data
CMD ["/app/gateway"]
