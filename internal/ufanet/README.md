# Ufanet / UCAMS

[Русский](README_RU.md)

The `ufanet` source discovers the live cameras accessible to a Ufanet account.
The catalog includes owned and shared intercoms and standalone UCAMS cameras.
When the same camera is also linked to an intercom, the catalog lists it once.

## Configuration

Add a Ufanet account to a writable `go2rtc.yaml`.

```yaml
ufanet:
  accounts:
    home:
      contract: "${UFANET_CONTRACT}"
      password: "${UFANET_PASSWORD}"
```

Set the environment variables for the go2rtc process or provide the credentials
as quoted YAML strings in the local configuration. Each account needs its own
alias. Go2rtc substitutes environment variables before parsing YAML, so their
values must be escaped for the quoting used in the configuration.

## Add cameras

1. Open **Add → Ufanet / UCAMS**.
2. Check the catalog and select **Add all streams**.
3. Open an imported stream from the main page.

The catalog API is `GET /api/ufanet`. An optional `account=home` query selects
an account. Each row provides a stream name in `id` and a stable
`ufanet://home/<camera-ref>` source in `url`. Imports use the standard streams
API with `If-None-Match: *` to preserve existing entries. Each new stream stores
the camera name, its location when provided, the camera type and the streaming
protocol as a YAML comment beside the source. The panel reports additions,
existing streams and failures.

The first stream keeps its original source and ID. Cameras that advertise more
streams get separate `/2` and `/3` sources and corresponding `_v2` and `_v3`
IDs. UCAMS supplies `streams_count` in the camera catalog or details. The
Android 4.4.0 player offers streams 1 and 2 when the count exceeds one, and
stream 3 when the count is three. Each source passes the chosen number as
`tracks=v1a1`, `v2a1`, or `v3a1`. When the count is unavailable, the catalog
includes the first stream.

## Live and low-latency transport

Go2rtc obtains a fresh signed UCAMS URL on every connection and reconnect. It
reuses the account and UCAMS access tokens while they are valid. Live HLS and
RTSP use go2rtc's built-in handlers and run in the slim image without FFmpeg.

The Android low-latency setting selects RTSP unless the camera advertises
`is_llhls_enabled` for the first video stream. The catalog adds RTSP sources
with a `/rtsp` suffix and an `_rtsp` ID suffix. For a camera that advertises
LL-HLS, the catalog offers its first low-latency stream as `/llhls` when
`ffmpeg: true` is set on that account. The same setting uses FFmpeg for
ordinary HLS. RTSP continues to use the built-in handler.

## Build from source

Build go2rtc with Go 1.26 or newer. From the repository root, build a slim Docker
image with the following command.

```sh
docker build --build-arg GO_VERSION=1.26 -f docker/slim.Dockerfile -t go2rtc-ufanet .
```

## Run the module tests

Run these commands from the repository root with Go 1.26+ and Node.js 22+.

```sh
go test -cover ./pkg/ufanet ./internal/ufanet
go test -race ./pkg/ufanet ./internal/ufanet ./internal/streams
node --test --experimental-test-coverage --test-coverage-include www/ufanet.js \
  --test-coverage-lines=100 --test-coverage-branches=100 --test-coverage-functions=100 \
  www/ufanet.test.mjs
```
