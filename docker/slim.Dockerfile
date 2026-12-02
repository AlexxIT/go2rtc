# syntax=docker/dockerfile:1

ARG GO_VERSION="1.27"

# 1. Build go2rtc binary
FROM --platform=$BUILDPLATFORM golang:${GO_VERSION}-alpine AS build

WORKDIR /build

RUN apk add --no-cache git

# Keep downloaded modules in a layer shared by all target architectures.
COPY go.mod go.sum ./
RUN go mod download

COPY . .

ARG TARGETOS
ARG TARGETARCH
ARG TARGETVARIANT

RUN --mount=type=cache,target=/root/.cache/go-build \
    GOOS="${TARGETOS}" GOARCH="${TARGETARCH}" GOARM="${TARGETVARIANT#v}" \
    CGO_ENABLED=0 go build -ldflags "-s -w" -trimpath -o /go2rtc


# 2. Final image
FROM alpine:3.24 AS runtime

RUN apk add --no-cache tini tzdata ca-certificates

COPY --from=build /go2rtc /usr/local/bin/

COPY --chmod=755 <<'EOF' /usr/local/bin/entrypoint
#!/bin/sh
set -ef

if [ -n "$APK_PACKAGES" ]; then
    mkdir -p /config/.apk-cache
    apk add --cache-dir /config/.apk-cache --cache-packages -- $APK_PACKAGES
fi

exec "$@"
EOF

EXPOSE 1984 8554 8555 8555/udp
ENTRYPOINT ["/sbin/tini", "--", "/usr/local/bin/entrypoint"]
VOLUME /config
WORKDIR /config

CMD ["go2rtc", "-config", "/config/go2rtc.yaml"]
