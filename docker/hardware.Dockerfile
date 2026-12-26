# syntax=docker/dockerfile:1

# 0. Prepare images
# https://packages.debian.org/trixie/ffmpeg
ARG DEBIAN_VERSION="trixie-slim"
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
FROM debian:${DEBIAN_VERSION} AS runtime

# Keep the hardware drivers explicit when skipping recommended packages.
# non-free for Intel QSV support (not used by go2rtc, just for tests)
RUN echo 'deb http://deb.debian.org/debian trixie non-free' > /etc/apt/sources.list.d/debian-non-free.list && \
    apt-get update && \
    apt-get install -y --no-install-recommends \
        ffmpeg tini python3 curl jq ca-certificates tzdata \
        i965-va-driver intel-media-va-driver-non-free \
        mesa-va-drivers vdpau-driver-all \
        libasound2-plugins && \
    rm -rf /var/lib/apt/lists/*

COPY --from=build /go2rtc /usr/local/bin/
COPY --from=download-cdn /web /var/www/go2rtc
COPY --chmod=755 docker/entrypoint.sh /usr/local/bin/

EXPOSE 1984 8554 8555 8555/udp
ENTRYPOINT ["/usr/bin/tini", "--", "/usr/local/bin/entrypoint.sh"]
VOLUME /config
WORKDIR /config
# https://github.com/NVIDIA/nvidia-docker/wiki/Installation-(Native-GPU-Support)
ENV NVIDIA_VISIBLE_DEVICES=all
ENV NVIDIA_DRIVER_CAPABILITIES=compute,video,utility
