# TP-Link Tapo

[`new in v1.2.0`](https://github.com/AlexxIT/go2rtc/releases/tag/v1.2.0)

[TP-Link Tapo](https://www.tapo.com/) proprietary camera protocol with **two-way audio** support.

- stream quality is the same as [RTSP protocol](https://www.tapo.com/en/faq/34/)
- use the **cloud password**, this is not the RTSP password! you do not need to add a login!
- you can also use **UPPERCASE** MD5 hash from your cloud password with `admin` username
- some new camera firmwares require SHA256 instead of MD5

## Configuration

```yaml
streams:
  # cloud password without username
  camera1: tapo://cloud-password@192.168.1.123
  # admin username and UPPERCASE MD5 cloud-password hash
  camera2: tapo://admin:UPPERCASE-MD5@192.168.1.123
  # admin username and UPPERCASE SHA256 cloud-password hash
  camera3: tapo://admin:UPPERCASE-SHA256@192.168.1.123
  # VGA stream (the so called substream, the lower resolution one)
  camera4: tapo://cloud-password@192.168.1.123?subtype=1 
  # HD stream (default)
  camera5: tapo://cloud-password@192.168.1.123?subtype=0 
  # second camera channel (for example, the other lens on a dual-lens camera)
  camera6: tapo://cloud-password@192.168.1.123?channel=1
  # ignore audio and two-way audio
  camera7: tapo://cloud-password@192.168.1.123#media=video
  # ignore two-way audio only
  camera8: tapo://cloud-password@192.168.1.123#backchannel=0
```

`channel` selects the camera channel and defaults to `0`. On dual-lens cameras,
use `?channel=1` to request the second lens. `subtype` selects the stream
resolution (`0` for HD, `1` for VGA); it does not select a lens.

- Ignore audio - `#media=video` or ignore video - `#media=audio`
- Ignore two-way audio API - `#backchannel=0`
- Same params work for `vigi://` sources
- video codec (H264 or H265) and audio codec (PCMA, PCMU, AAC or Opus) are detected from the stream
- if the camera sends no stream (privacy mode), the source has no video and audio, so go2rtc takes them from the next source

```bash
echo -n "cloud password" | md5 | awk '{print toupper($0)}'
echo -n "cloud password" | shasum -a 256 | awk '{print toupper($0)}'
```

## TP-Link Kasa

[`new in v1.7.0`](https://github.com/AlexxIT/go2rtc/releases/tag/v1.7.0)

> [!NOTE]
> This source should be moved to separate module. Because it's source code not related to Tapo.

[TP-Link Kasa](https://www.kasasmart.com/) non-standard protocol [more info](https://medium.com/@hu3vjeen/reverse-engineering-tp-link-kc100-bac4641bf1cd).

- `username` - urlsafe email, `alex@gmail.com` -> `alex%40gmail.com`
- `password` - base64password, `secret1` -> `c2VjcmV0MQ==`

```yaml
streams:
  kc401: kasa://username:password@192.168.1.123:19443/https/stream/mixed
```

Tested: KD110, KC200, KC401, KC420WS, EC71.

## TP-Link Vigi

[`new in v1.9.8`](https://github.com/AlexxIT/go2rtc/releases/tag/v1.9.8)

[TP-Link VIGI](https://www.vigi.com/) cameras. These are cameras from a different sub-brand, but the format is very similar to Tapo. Only the authorization is different. Read more [here](https://github.com/AlexxIT/go2rtc/issues/1470).

```yaml
streams:
  camera1: vigi://admin:{password}@192.168.1.123
```
