# Saga-Server als Container. Runner gehören auf eigene Rechner (systemd), nicht hierher.
FROM node:22-trixie-slim AS web
WORKDIR /src/web
COPY web/package.json web/package-lock.json ./
RUN npm ci --no-audit --no-fund
COPY web/ ./
RUN npm run build

FROM golang:1.27-trixie AS bau
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
COPY --from=web /src/web/dist ./web/dist
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /saga .

FROM debian:13-slim
RUN apt-get update && apt-get install -y --no-install-recommends git ca-certificates && rm -rf /var/lib/apt/lists/* \
 && useradd --system --uid 10001 --home /var/lib/saga --shell /usr/sbin/nologin saga \
 && install -d -o saga -g saga -m 0700 /var/lib/saga
COPY --from=bau /saga /usr/local/bin/saga
USER saga
ENV HOME=/var/lib/saga SAGA_GEHEIM_SCHLUESSEL=/run/secrets/saga_geheim
VOLUME /var/lib/saga
EXPOSE 7420 2222
ENTRYPOINT ["/usr/local/bin/saga", "server", "-data", "/var/lib/saga", "-addr", ":7420"]
