# UniFi Protect

UniFi Protect cameras with a speaker (for example G4 Doorbell Pro, Doorbell Lite, G4/G6 Instant) support **talkback** (two-way audio) via the Protect integration API.

The `unifi://` source provides the audio backchannel in pure Go (no FFmpeg or `exec` module required). Video and audio from the camera come from the usual RTSP source.

## Setup

1. Create an API key for the UniFi Protect integration API.
2. Open **WebUI → Add → UniFi Protect** and enter your Protect host and API key to list speaker-capable cameras with their full `unifi://` URLs (or query `https://192.168.1.1/proxy/protect/integration/v1/cameras` with `X-API-KEY`).
3. Pair the `unifi://` source with the camera's RTSP stream (with `#backchannel=0` so RTSP does not compete for the backchannel). Prefer environment variable substitution (`${UNIFI_API_KEY}`) over placing the key inline:

```yaml
streams:
  doorbell:
    - rtspx://192.168.1.1:7441/<alias>#backchannel=0
    - unifi://192.168.1.1/<camera_id>?api_key=${UNIFI_API_KEY}
```

## TLS and credentials

- Requests always use HTTPS so `X-API-KEY` is never sent in cleartext. Following go2rtc's `xnet` convention, self-signed certificates are accepted automatically for IP addresses (skipping certificate verification on the LAN), while hostnames require a trusted certificate.
- Redirects are never followed, so `X-API-KEY` cannot be forwarded to another host.
- Configured sources have `api_key` masked in `/api/streams` and logs at startup. Sources added dynamically via the API are masked once dialed.

## How it works

- **Passive viewing:** The talkback session (`POST /talkback-session`) is opened only after the first microphone RTP packet arrives. Normal live viewing does not activate the camera speaker.
- **Direct Opus RTP passthrough:** Clients send Opus (`opus/48000/2` or `opus/48000`, standard for WebRTC) and go2rtc forwards clean RFC 7587 Opus RTP packets directly to the Protect talkback UDP endpoint with no transcoding.
- **Multiple clients and idle release:** All connected microphones remain attached; the active speaker holds the channel until silent for 300 ms, then another caller can take over without dropping existing clients. When microphone audio stops, go2rtc stops sending RTP immediately so the camera releases its speaker; after 60 seconds of silence the UDP socket is closed and the next talk burst opens a fresh talkback session.
- **Scope:** Supports Protect cameras whose talkback session uses `opus` over `rtp://`. Legacy `aac`/`vorbis` sessions and G.711-only clients are not transcoded.
