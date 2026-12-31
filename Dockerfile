FROM node:26-alpine AS ui
WORKDIR /src/ui
COPY ui/package.json ui/package-lock.json ./
RUN npm ci --no-fund --no-audit
COPY ui .
ARG VERSION
RUN VERSION="$VERSION" npm run build

FROM golang:1.26-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
COPY --from=ui /src/web ./web
RUN CGO_ENABLED=0 go build -buildvcs=false -trimpath -ldflags="-s -w" -o /mdns-intercom .

FROM scratch
LABEL org.opencontainers.image.source="https://github.com/ericgla/mdns-intercom"
LABEL org.opencontainers.image.licenses="MIT"
COPY --from=build /mdns-intercom /mdns-intercom
# Notification services are reached over HTTPS.
COPY --from=build /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/
USER 99:100
WORKDIR /config
ENTRYPOINT ["/mdns-intercom", "-config", "/config/config.json"]
