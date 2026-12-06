FROM golang:1.27.4-bookworm AS build

WORKDIR /src
COPY go.mod go.sum* ./
RUN go mod download

COPY . .
RUN CGO_ENABLED=0 GOOS=linux go build \
    -trimpath \
    -ldflags="-s -w" \
    -o /out/api \
    ./cmd/api
RUN CGO_ENABLED=0 GOOS=linux go build \
    -trimpath \
    -ldflags="-s -w" \
    -o /out/storage-migrate \
    ./cmd/storage-migrate
RUN CGO_ENABLED=0 GOOS=linux go build \
    -trimpath \
    -ldflags="-s -w" \
    -o /out/watchdog \
    ./cmd/watchdog
RUN CGO_ENABLED=0 GOOS=linux go build \
    -trimpath \
    -ldflags="-s -w" \
    -o /out/accessbot \
    ./cmd/accessbot

FROM alpine:3.24

RUN apk add --no-cache ca-certificates tzdata \
    && addgroup -S onlineprorab \
    && adduser -S -G onlineprorab -h /app onlineprorab \
    && mkdir -p /app /data/uploads \
    && chown -R onlineprorab:onlineprorab /app /data

WORKDIR /app
COPY --from=build --chown=onlineprorab:onlineprorab /out/api /app/api
COPY --from=build --chown=onlineprorab:onlineprorab /out/storage-migrate /app/storage-migrate
COPY --from=build --chown=onlineprorab:onlineprorab /out/watchdog /app/watchdog
COPY --from=build --chown=onlineprorab:onlineprorab /out/accessbot /app/accessbot

ENV HTTP_ADDR=:8080
ENV UPLOAD_DIR=/data/uploads

USER onlineprorab

EXPOSE 8080

HEALTHCHECK --interval=30s --timeout=3s --start-period=10s --retries=3 \
  CMD wget -qO- http://127.0.0.1:8080/health >/dev/null || exit 1

ENTRYPOINT ["/app/api"]
