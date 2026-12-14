# syntax=docker/dockerfile:1.7
ARG KALIP_INIT_IMAGE=ghcr.io/carlos-sarmiento/kalip-init:latest
FROM ${KALIP_INIT_IMAGE} AS kalip-init

FROM node:lts-alpine AS web
WORKDIR /web
COPY web/package.json web/pnpm-lock.yaml web/pnpm-workspace.yaml ./
# Node 26 no longer ships corepack; install the pnpm package.json pins.
RUN npm install --global "pnpm@$(node -p "require('./package.json').packageManager.split('@')[1]")"
RUN pnpm install --frozen-lockfile
COPY web/ ./
RUN pnpm build

FROM golang:alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download && go mod verify
COPY . .
COPY --from=web /web/dist ./web/dist
RUN version="$(cat VERSION)" \
    && CGO_ENABLED=0 go build -trimpath -ldflags="-s -w -X main.version=${version}" -o /out/short ./cmd/short

FROM alpine:latest

# /run/short receives the Kalip-rendered config; /var/lib/short is the data
# volume (database and blobs) and /var/backups/short the backup snapshot
# volume. All are 1777 so any deployer-chosen uid:gid can use them.
RUN apk add --no-cache ca-certificates tzdata \
    && install -d -m 1777 /run/short /var/lib/short /var/backups/short

COPY --from=build /out/short /usr/local/bin/short
COPY --from=kalip-init /usr/local/bin/kalip-init /usr/local/bin/kalip-init
COPY --chmod=0755 scripts/short-entrypoint.sh /usr/local/bin/short-entrypoint
RUN chmod -R a+rX /usr/local/bin

ENV HOME=/tmp
USER 10001:10001
WORKDIR /var/lib/short
EXPOSE 8080 8081
ENTRYPOINT ["/usr/local/bin/short-entrypoint"]
CMD ["/usr/local/bin/short", "-config", "/run/short/config.yaml"]
