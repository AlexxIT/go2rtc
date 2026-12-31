# UniFi Protect

UniFi Protect cameras with a speaker (for example G4 Doorbell Pro, Doorbell Lite, G4/G6 Instant, AI Turret) support **talkback** (two-way audio) via the Protect integration API.

The `unifi://` source provides the audio backchannel in pure Go (no FFmpeg or `exec` module required). Video and audio from the camera come from the usual RTSP source.

## Setup

1. Create an API key for the UniFi Protect integration API.
2. Find the camera ID:
   ```sh
   curl -sk -H "X-API-KEY: <api_key>" https://192.168.1.1/proxy/protect/integration/v1/cameras
   ```
3. Pair the `unifi://` source with the camera's RTSP stream (with `#backchannel=0` so RTSP does not compete for the backchannel). Prefer environment variable substitution (`${UNIFI_API_KEY}`) over placing the key inline:

```yaml
streams:
  doorbell:
    - rtspx://192.168.1.1:7441/<alias>#backchannel=0
    - unifi://192.168.1.1/<camera_id>?api_key=${UNIFI_API_KEY}
```

### AAC cameras (WebRTC → G.722 → AAC)

For cameras whose talkback session uses AAC (ADTS over UDP), or cameras whose firmware requires AAC-ADTS even when Protect advertises Opus (such as AI Turret), add `&audio=aac` (or `&audio=aac/22050` to force a specific sample rate):

```yaml
streams:
  turret:
    - rtspx://192.168.1.1:7441/<alias>#backchannel=0
    - unifi://192.168.1.1/<camera_id>?api_key=${UNIFI_API_KEY}&audio=aac
```

WebRTC clients automatically negotiate `G.722` (16 kHz) and go2rtc transcodes it in pure Go to mono AAC-LC ADTS at the sample rate requested by Protect (or the explicit rate in `audio=aac/<rate>`).

## TLS and credentials

- Requests always use HTTPS so `X-API-KEY` is never sent in cleartext. Following go2rtc's `xnet` convention, self-signed certificates are accepted automatically for IP addresses (skipping certificate verification on the LAN), while hostnames require a trusted certificate.
- Redirects are never followed, so `X-API-KEY` cannot be forwarded to another host.
- `api_key` is masked in `/api/streams` and logs once dialed.

## How it works

- **Passive viewing:** The talkback session (`POST /talkback-session`) is opened only after the first microphone packet arrives. Normal live viewing does not activate the camera speaker.
- **Opus RTP passthrough (default):** WebRTC clients send Opus (`opus/48000/2` or `opus/48000`) and go2rtc forwards clean RFC 7587 Opus RTP packets directly to the Protect talkback UDP endpoint with no transcoding.
- **Native AAC-LC ADTS transcoding:** With `&audio=aac` (or non-Opus clients sending G.722, G.711, PCM, or AAC), go2rtc transcodes in pure Go via `pkg/transcode` and `pkg/aac` and streams ADTS frames over UDP.
- **Multiple clients and idle release:** All connected microphones remain attached; the active speaker holds the channel until silent for 300 ms, then another caller can take over without dropping existing clients. When microphone audio stops, go2rtc stops sending UDP immediately so the camera releases its speaker; after 60 seconds of silence the UDP socket is closed and the next talk burst opens a fresh talkback session.
- **Scope:** Supports Protect cameras using `opus` (RTP) or `aac` (ADTS over UDP). Legacy `vorbis` sessions are not supported.
