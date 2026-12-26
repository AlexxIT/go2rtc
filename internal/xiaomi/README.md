# Xiaomi Mi Home

[`new in v1.9.13`](https://github.com/AlexxIT/go2rtc/releases/tag/v1.9.13)

This source allows you to view cameras from the [Xiaomi Mi Home](https://home.mi.com/) ecosystem.

Since 2020, Xiaomi has introduced a unified protocol for cameras called `miss`. I think it means **Mi Secure Streaming**. Until this point, the camera protocols were in chaos. Almost every model had different authorization, encryption, command lists, and media packet formats.

go2rtc supports two formats: `xiaomi/mess` and `xiaomi/legacy`.
And multiple P2P protocols: `cs2+udp`, `cs2+tcp`, several versions of `tutk+udp`.

Almost all cameras in the `xiaomi/mess` format and the `cs2` protocol work well.
Older `xiaomi/legacy` format cameras may have support issues.
The `tutk` protocol is the worst thing that's ever happened to the P2P world. It works terribly.

**Important:**

1. **Not all cameras are supported**. The list of supported cameras is collected in [this file](DEVICES.md).
2. Each time you connect to the camera, you need Internet access to obtain encryption keys.
3. Connection to the camera is local only: the camera and go2rtc server must be on the same local network, and the firewall must allow incoming connections to go2rtc.

**Features:**

- Multiple Xiaomi accounts supported
- Cameras from multiple regions are supported for a single account
- Two-way audio is supported
- Cameras with multiple lenses are supported

## Setup

1. Go to go2rtc WebUI > Add > Xiaomi > Login with username and password
2. Receive verification code by email or phone if required.
3. Complete the captcha if required.
4. If everything is OK, your account will be added, and you can load cameras from it.

**Example**

```yaml
xiaomi:
  1234567890: V1:***

streams:
  xiaomi1: xiaomi://1234567890:cn@192.168.1.123?did=9876543210&model=isa.camera.hlc7
```

## Configuration

Quality in the `miss` protocol is specified by a number from 0 to 5. Usually 0 means auto, 1 - sd, 2 - hd.
Go2rtc by default sets quality to 2. But some new cameras have HD quality at number 3.
Old cameras may have broken codec settings at number 3, so this number should not be set for all cameras.

You can change camera quality: `subtype=hd/sd/auto/0-5`.

```yaml
streams:
  xiaomi1: xiaomi://***&subtype=sd
```

You can use a second channel for dual cameras: `channel=2`.

```yaml
streams:
  xiaomi1: xiaomi://***&channel=2
```

Battery cameras that connect through a hub (e.g. `mxiang.camera.mwc11` cameras with the `mxiang.camera.mwc10` hub) have no IP of their own. Use the hub's IP, DID and model, and select the camera with `subdid=<camera DID>`:

```yaml
streams:
  xiaomi1: xiaomi://<userid>:<region>@<hub-ip>?did=<hub-did>&model=<hub-model>&subdid=<cam-did>
```

These cameras sleep most of the time; the hub wakes them on request, so the first frame can take a few seconds.

## Pan and tilt

Cameras with a motor turn over the stream's own session. If nobody is watching, the stream is started for the command and kept for 10 seconds.

- `POST /api/xiaomi/motor?src=<stream>&operation=<1-4>`: one step left, right, up or down.
- `GET /api/xiaomi/motor/position?src=<stream>`: where the camera points, `{"angle":54,"elevation":56}`, on the camera's own 1 to 101 scale.
- `POST /api/xiaomi/motor/position?src=<stream>&angle=<1-101>&elevation=<1-101>`: turn there. Direct C300 v2 sessions (`xiaomi.camera.c01a01`) use operation 13 with position feedback. An explicit native target already within ±2 units on each axis succeeds without another move. Other models retain step-based positioning. This also applies to preset moves.
- `POST /api/xiaomi/motor/center?src=<stream>`: center at 50/50 in camera units. Direct C300 v2 sessions use native positioning with a tolerance of ±3 pan and ±5 tilt; other position-capable models use the existing step-based MoveTo. If the initial native position is outside tolerance, native moves require two consecutive in-range readings different from the starting point (±2 per axis for explicit targets, ±3/±5 for centering). An unconfirmed native move returns an error without a second movement command.
- `POST /api/xiaomi/motor/calibrate?src=<stream>`: the camera's own calibration, which turns it through its whole range.
- `GET /api/xiaomi/motor/presets?src=<stream>`: saved positions. `PUT ...&name=door` saves where the camera points now, `POST ...&name=door` turns there, `DELETE ...&name=door` removes it.

Presets are kept in the config, and the ONVIF server offers them too (`GetPresets`, `SetPreset`, `GotoPreset`, `RemovePreset`):

```yaml
ptz_presets:
  living_room:
    door: [54, 56]
```

Position and presets need a camera that reports its position (step-based HTTP positioning and presets tested on C200 `chuangmi.camera.046c04` and C300 v2 `xiaomi.camera.c01a01`).
