# Wyze

[`new in v1.9.14`](https://github.com/AlexxIT/go2rtc/releases/tag/v1.9.14) by [@seydx](https://github.com/seydx)

This source allows you to stream from [Wyze](https://wyze.com/) cameras using native P2P protocol without the Wyze app or SDK.

**Important:**

1. **Requires Wyze account**. You need to login once via the WebUI to load your cameras.
2. **DTLS or plain TUTK**. A camera with DTLS firmware needs `dtls=true`; an older one, such as the v1, streams with `dtls=false`.
3. Internet access is only needed when loading cameras from your account. After that, all streaming is local P2P.
4. Connection to the camera is local only (direct P2P to camera IP, or to the base station's IP for cameras behind a base station).

**Features:**

- H.264 and H.265 video codec support
- AAC, G.711, PCM, and Opus audio codec support
- Two-way audio (intercom) support
- Resolution switching (HD/SD)

## Setup

1. Get your API Key from [Wyze Developer Portal](https://support.wyze.com/hc/en-us/articles/16129834216731)
2. Go to go2rtc WebUI > Add > Wyze
3. Enter your API ID, API Key, email, and password
4. Select cameras to add - stream URLs are generated automatically

**Example Config**

```yaml
wyze:
  user@email.com:
    api_id: "your-api-id"
    api_key: "your-api-key"
    password: "yourpassword"    # or MD5 triple-hash with "md5:" prefix

streams:
  wyze_cam: wyze://192.168.1.123?uid=WYZEUID1234567890AB&enr=xxx&mac=AABBCCDDEEFF&model=HL_CAM4&dtls=true
```

## Stream URL Format

The stream URL is automatically generated when you add cameras via the WebUI:

```
wyze://[IP]?uid=[P2P_ID]&enr=[ENR]&mac=[MAC]&model=[MODEL]&subtype=[hd|sd]&dtls=true
```

| Parameter    | Description                                         |
|--------------|-----------------------------------------------------|
| `IP`         | Camera's local IP address                           |
| `uid`        | P2P identifier (20 chars)                           |
| `enr`        | Encryption key for DTLS                             |
| `mac`        | Device MAC address                                  |
| `model`      | Camera model (e.g., HL_CAM4)                        |
| `dtls`       | `true`: DTLS; else plain TUTK (default)             |
| `subtype`    | Camera resolution: `hd` or `sd` (default: `hd`)     |
| `audio`      | `false`: no audio track and no intercom             |
| `sweep`      | `true`: find the port of a camera that does not answer on 32761 by a port sweep (DTLS) |
| `remote`     | `true`: find a camera that does not answer on the LAN with the TUTK servers (DTLS) |
| `parent_mac` | Base station MAC, for cameras behind a base station |
| `parent_enr` | Base station ENR, for cameras behind a base station |

## Configuration

### Resolution

You can change the camera's resolution using the `subtype` parameter:

```yaml
streams:
  wyze_hd: wyze://...&subtype=hd
  wyze_sd: wyze://...&subtype=sd
```

### Cameras on Another Network

With `remote=true`, go2rtc asks the TUTK servers for a camera that does not answer at its IP. The servers give the camera's public address, and the camera opens its router for this connection. Port forwarding is not necessary. `IP` can be empty.

```yaml
streams:
  wyze_remote: wyze://192.168.1.123?uid=WYZEUID1234567890AB&enr=xxx&mac=AABBCCDDEEFF&model=HL_CAM4&dtls=true&remote=true
```

- The connection is direct. If one of the two routers does not permit that, the dial fails: relay is not supported.
- The first dial waits 5 seconds for the LAN. After a session over the internet, the next dial starts with the servers.
- UDP to ports 10240 and 3478 must be open to the internet.

### Cameras Behind a Base Station

The Wyze Cam Outdoor connects to its base station's own Wi-Fi, so it isn't reachable on your LAN. The WebUI handles this automatically: the stream URL points to the base station's IP and adds `parent_mac` and `parent_enr`.

```yaml
streams:
  wyze_outdoor: wyze://192.168.1.124?uid=WYZEUID1234567890AB&enr=xxx&mac=AABBCCDDEEFF&model=WVOD1&dtls=true&parent_mac=AABBCCDDEE00&parent_enr=yyy
```

- The camera and its base station share one P2P UID. The DTLS session uses the base station's ENR and MAC.
- The camera is selected by MAC and woken up, so the first frame takes a few seconds longer.
- The camera answers the challenge with status 6; the key is the camera's ENR followed by the base station's.
- Video only: the camera's G.726 audio isn't supported, so the stream has no audio track.

### Two-Way Audio

Two-way audio (intercom) is supported automatically. When a consumer sends audio to the stream, it will be transmitted to the camera's speaker.

## Camera Compatibility

| Name                        | Model          | Firmware     | Protocol | Encryption | Codecs     | Notes |
|-----------------------------|----------------|--------------|----------|------------|------------|-------|
| Wyze Cam v4                 | HL_CAM4        | 4.52.9.4188  | TUTK     | TransCode  | h264, aac  |       |
|                             |                | 4.52.9.5332  | TUTK     | HMAC-SHA1  | h264, aac  |       |
|                             |                | 4.52.17.26   | TUTK     |            |            | Light: K10822 |
| Wyze Cam v3 Pro             | HL_CAM3P       |              | TUTK     |            |            |       |
| Wyze Cam v3                 | WYZE_CAKP2JFUS | 4.36.14.3497 | TUTK     | TransCode  | h264, pcm  |       |
| Wyze Cam v2                 | WYZEC1-JZ      | 4.9.9.3006   | TUTK     | TransCode  | h264, pcmu |       |
| Wyze Cam v1                 | WYZEC1         |              | TUTK     |            |            | `dtls=false`. One resolution: no SetResolution (K10052), so `sd` is also 1080p |
| Wyze Cam Pan v4             | HL_PAN4        |              | Gwell*   |            |            | The cloud gives no TUTK UID |
| Wyze Cam Pan v3             | HL_PAN3        |              | TUTK     |            |            |       |
| Wyze Cam Pan v2             | HL_PAN2        |              | TUTK     |            |            |       |
| Wyze Cam Pan Pro            | HL_PANP        |              | TUTK     |            |            |       |
| Wyze Cam Pan v1             | WYZECP1_JEF    |              | TUTK     |            |            | `dtls=false`. TUTK SDK 3.1.10 uses the Session25 commands. Not confirmed on hardware |
| Wyze Cam OG                 | GW_GC1         |              | Gwell*   |            |            |       |
| Wyze Cam OG Telephoto       | GW_GC2         |              | Gwell*   |            |            |       |
| Wyze Cam OG (2025)          |                |              | Gwell*   |            |            |       |
| Wyze Cam Outdoor v2         | HL_WCO2        |              | TUTK     |            |            |       |
| Wyze Cam Outdoor v1         | WVOD1          | 4.17.4.450   | TUTK     | TransCode  | h264**     |       |
| Wyze Cam Floodlight Pro     | LD_CFP         |              | WebRTC***|            |            |       |
| Wyze Cam Floodlight v2      | HL_CFL2        |              | TUTK     |            |            | No discovery reply on UDP 32761: use `sweep=true`. Light: K10790 |
| Wyze Cam Floodlight         | WYZE_CAKP2JFUS |              | TUTK     |            |            |       |
| Wyze Video Doorbell v2      | HL_DB2         | 4.51.3.4992  | TUTK     | TransCode  | h264, pcm  |       |
| Wyze Video Doorbell v1      | WYZEDB3        | 4.25.1.333   | TUTK     | DTLS       | h264, pcml |       |
| Wyze Video Doorbell Pro     | GW_BE1         |              | WebRTC***|            |            |       |
| Wyze Battery Video Doorbell |                |              | ?        |            |            |       |
| Wyze Duo Cam Doorbell       | GW_DBD         |              | WebRTC***|            |            |       |
| Wyze Battery Cam Pro        | AN_RSCW        |              | ?        |            |            |       |
| Wyze Solar Cam Pan          |                |              | ?        |            |            |       |
| Wyze Duo Cam Pan            | GW_DUO         | 1.0.0.154    | WebRTC***|            |            |       |
| Wyze Window Cam             | GW_WC          |              | Gwell*   |            |            |       |
| Wyze Bulb Cam               | HL_BC          | 21.1.7.1256  | WebRTC***|            |            | TUTK discovery times out on current firmware. Light: K10790 |

_* Gwell based protocols are not yet supported._

_** Via its base station (WVODB1, firmware 4.16.4.545). The camera's G.726 audio isn't supported._

_*** No TUTK: use the `webrtc` source with `#format=wyze`._
