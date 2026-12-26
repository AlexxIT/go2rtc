# syntax=docker/dockerfile:1

# 0. Prepare images
ARG PYTHON_VERSION="3.14-slim-bookworm"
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


# 2. Download CDN dependencies for offline web UI
FROM --platform=$BUILDPLATFORM alpine AS download-cdn
RUN apk add --no-cache wget
COPY www/ /web/
COPY docker/download_cdn.sh /tmp/
RUN sh /tmp/download_cdn.sh /web


# 3. Final image
FROM python:${PYTHON_VERSION} AS runtime

# Install tini (for signal handling) and common tools for the echo source.
# libasound2-plugins for ALSA support
RUN apt-get update && \
    apt-get install -y --no-install-recommends \
        tini curl jq ca-certificates tzdata libasound2-plugins && \
    rm -rf /var/lib/apt/lists/*

ADD --chmod=755 \
    --checksum=sha256:6485402228ae8cf80d7993d9cfa007873222728d0a1359720e0f694a62e75ab2 \
    https://github.com/MarcA711/Rockchip-FFmpeg-Builds/releases/download/7.1-1/ffmpeg \
    /usr/local/bin/ffmpeg
COPY --from=build /go2rtc /usr/local/bin/
COPY --from=download-cdn /web /var/www/go2rtc
COPY --chmod=755 docker/entrypoint.sh /usr/local/bin/

EXPOSE 1984 8554 8555 8555/udp
ENTRYPOINT ["/usr/bin/tini", "--", "/usr/local/bin/entrypoint.sh"]
VOLUME /config
WORKDIR /config
