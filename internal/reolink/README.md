# Reolink

Connect go2rtc directly to a Reolink camera on a trusted local network. This experimental integration uses Reolink’s Baichuan protocol for video, microphone audio, and talkback.

- H.264/H.265 video from `main`, `sub`, and `extern` profiles
- AAC audio or camera ADPCM converted to PCMA
- PCMA/PCMU/PCM/PCML two-way audio converted to camera ADPCM
- Direct LAN TCP or UID-discovered LAN-P2P over reliable UDP
- Explicit NVR and multi-lens channels

No FFmpeg, RTSP, or HTTP-FLV input bridge is required.

Start with [one camera](#quick-start). See [Compatibility](#compatibility) for tested models and [Security and limits](#security-and-limits) before enabling discovery.

## Quick start

Set `REOLINK_USER` and `REOLINK_PASSWORD` in the go2rtc environment. URL-encode reserved characters in either value. For example, write `@` as `%40`. Replace `camera.local` with your camera’s address.

```yaml
streams:
  camera: reolink://${REOLINK_USER}:${REOLINK_PASSWORD}@camera.local/main?audio=1&backchannel=1
```

This source uses TCP port `9000` and channel `0`. It supplies main-stream video, microphone audio and talkback when supported. If the microphone is missing or disabled, set `audio=0` so startup does not wait for audio. Set `backchannel=0` to disable talkback.

To watch or record this stream, open `rtsp://go2rtc.local:8554/camera` in your player or recorder. Replace `go2rtc.local` with the address of the machine running go2rtc. The last part of the URL is the stream name from the configuration above.

For an NVR or a multi-lens camera, select the channel on the source URL. For example, use `/main?channel=1` for the main profile on channel 1.

## Compatibility

The adapter discovers the selected profile's codecs from live media and probes talkback directly. Model identity, observed channels, and capability-query status are diagnostic. They do not select a model-specific media path.

Project hardware tests cover these profiles and features.

- E1 Zoom/E340 `main` and `sub` over TCP
- dual-lens TrackFlex `main` and `sub` on both channels over TCP and UID/LAN-P2P
- H.264, H.265, AAC, and talkback across those tests

Current Reolink specifications place [E1 Outdoor Pro](https://reolink.com/us/product/e1-outdoor-pro/), [Duo 3 PoE](https://support.reolink.com/c/duo-3-poe/), and [TrackMix PoE](https://reolink.com/us/product/reolink-trackmix-poe/) inside the same codec, profile, and talkback envelope. Other likely compatibility candidates include Duo 2 WiFi, TrackMix WiFi 6, and RLC-1212A. These are compatibility candidates, not tested support claims for this adapter.

### Community test reports

- **Video Doorbell PoE (D340P), firmware `3.0.0.7106_2609241883`.** Main and extern video, camera audio, and talkback worked. [Report](https://github.com/AlexxIT/go2rtc/pull/2413#issuecomment-6862976195)
- **RLC-823S2 and Video Doorbell PoE.** Main and extern worked on the RLC-823S2, and sub worked on two doorbells, with audio and talkback. The reporter saw Intel VAAPI detection crashes with FFmpeg 8.0 and reports stable detection with software decoding. [Report](https://github.com/AlexxIT/go2rtc/pull/2413#issuecomment-7095339748)
- **Elite Pro Floodlight PoE (F760P), firmware `v3.2.0.5932_2601201959`.** H.265 main video worked. Talkback worked from the H.264 sub view. [Report](https://github.com/AlexxIT/go2rtc/pull/2413#issuecomment-6862976195)
- **RLC-833A, RLC-811A, RLC-510WA, E1 Pro, and Video Doorbell PoE.** Video and camera audio worked over one connection per camera. The four models with speakers also supported talkback. The [RLC-510WA has no speaker](https://github.com/AlexxIT/go2rtc/pull/2413#issuecomment-7424607962). This [test](https://github.com/AlexxIT/go2rtc/pull/2413#issuecomment-6727321058) used go2rtc 1.9.14 with PR commit `3b7f07b` and two additional talkback patches.
- **Duo 2 PoE and RLC-811A.** A reporter confirmed the login fix. [Report](https://github.com/AlexxIT/go2rtc/pull/2413#issuecomment-6320310020)

## Configuration

### Choosing profiles

Use one source when a single profile supplies everything you need. All consumers of that source share its preview. Configuring the same source under another name opens an independent session when used.

**Separate streams.** Use the main stream for recording and the lower-bandwidth substream for live view. This example puts talkback on `camera_clear`, for browsers that can play the main stream over WebRTC.

```yaml
streams:
  camera_clear: reolink://${REOLINK_USER}:${REOLINK_PASSWORD}@camera.local/main?audio=1&backchannel=1
  camera_fluent: reolink://${REOLINK_USER}:${REOLINK_PASSWORD}@camera.local/sub?audio=1&backchannel=0
```

Enable talkback on only one profile per camera channel. Both profiles can supply microphone audio. If several sources offer talkback, go2rtc selects the first compatible source in listed order. Concurrent talk sessions on the same channel compete for one speaker.

[Frigate uses WebRTC for talkback](https://docs.frigate.video/configuration/live/). If your browser cannot play H.265 from `main`, set `backchannel=0` on `camera_clear` and `backchannel=1` on `camera_fluent` if it supplies H.264. Open `camera_fluent` for talkback and keep recording `camera_clear`.

**One stream using two profiles.** To combine main video with substream audio and talkback under one name, use this layout instead. Each profile opens its own preview connection by default.

```yaml
streams:
  camera:
    - reolink://${REOLINK_USER}:${REOLINK_PASSWORD}@camera.local/main?audio=0&backchannel=0
    - reolink://${REOLINK_USER}:${REOLINK_PASSWORD}@camera.local/sub?video=0&audio=1&backchannel=1
```

The second source uses `video=0` because the main stream supplies the picture. Set `audio=0` there as well for talkback only. The camera still sends its stream to go2rtc, so use `sub` to reduce bandwidth.

### Audio and talkback

The camera microphone and speaker work independently.

| `audio` | `backchannel` | Result |
|---|---|---|
| `1` | `1` | Receive camera audio and send talkback |
| `1` | `0` | Receive camera audio only |
| `0` | `1` | Send talkback only |
| `0` | `0` | No audio in either direction |

If the connection stays healthy, a failed talkback capability probe leaves video and microphone audio available. go2rtc retries the probe on reconnect. Talkback-only sources require a successful probe. On a single-channel camera that reports no speaker, talkback stays unavailable.

Some cameras may reject the extra talkback login. go2rtc then uses the preview connection. Use `options=talksocket:false` to always share that connection. UID talkback always uses the preview connection.

By default, go2rtc uses the camera's first supported mono format and prefers 16 kHz over lower rates when available. It can upsample lower-rate input, including 8 kHz browser audio. Set `options=talkrate:8000` to request 8 kHz and allow downsampling when the camera offers that rate. If the camera lacks the requested rate, video and camera audio can still stream. A talkback-only source reports a setup error.

## Advanced configuration

### UID discovery

If you connect using the camera’s UID, set `REOLINK_UID` and use the example below. By default, go2rtc looks for the camera on the same local network.

```yaml
streams:
  camera_uid: reolink://${REOLINK_USER}:${REOLINK_PASSWORD}@${REOLINK_UID}/main?transport=uid
```

**Advanced setup.** Use `local` to choose the local network address go2rtc uses for discovery and streaming. To discover a camera on another subnet, set `broadcast` to that subnet’s broadcast address. The router must forward the broadcast and allow replies back. Replace the example addresses with your own.

```yaml
streams:
  camera_uid_routed: reolink://${REOLINK_USER}:${REOLINK_PASSWORD}@${REOLINK_UID}/main?transport=uid&local=192.0.2.10&broadcast=198.51.100.255
```

### Camera URL reference

These options go on the `reolink://` URL in the go2rtc configuration.

For TCP, use `reolink://username:password@host[:port]/profile`.
For LAN-P2P, use `reolink://username:password@camera-uid/profile?transport=uid`.

Use each query key at most once. Unknown keys are rejected. At least one of video, audio or backchannel must remain enabled.

| Option | Values | Default | Purpose |
|---|---|---|---|
| TCP `:port` | `1`-`65535` | `9000` | Baichuan TCP port. Invalid with UID transport |
| `profile` path | `main`, `sub`, `extern` | `main` | Camera stream. `extern` is a camera-dependent third profile |
| `stream` | `main`, `sub`, `extern` | `main` | Query-form alternative to the profile path. Do not set both |
| `channel` | `0`-`255` | `0` | NVR or multi-lens channel |
| `transport` | `tcp`, `uid` | `tcp` | Direct TCP or local UID discovery and LAN-P2P over reliable UDP |
| `local` | IPv4 address assigned to this host | all active interfaces | Bind UID discovery and the resulting LAN-P2P socket to that address. UID only |
| `broadcast` | IPv4 address | each active interface's subnet broadcast | Override the UID discovery destination. UID only |
| `video` | `0`/`1`, `false`/`true` | enabled | Allow go2rtc to forward video from this source |
| `audio` | `0`/`1`, `false`/`true` | enabled | Allow go2rtc to forward microphone audio from this source |
| `backchannel` | `0`/`1` | enabled | Enable talkback to the camera speaker when supported |
| `options` | comma-separated list | per option | See [Stream options](#stream-options) |

The aliases `mainStream`, `subStream`, `ext` and `externStream` are accepted for compatibility.

### Stream options

Separate entries in `options` with commas. For boolean options, a bare name turns the option on. Use `name:true` or `name:false` to set it explicitly.

| Option | Default | Applies to | What it does |
|---|---|---|---|
| `quickack` | Off | Linux TCP | May reduce stalls from delayed TCP acknowledgements, at the cost of one extra socket call per successful read and potentially more ACK traffic. |
| `sharedtcp` | Off | TCP | Shares a socket among profiles with the same group number, camera address, port, login, and transport settings. |
| `refetch` | On for eligible streams | TCP video with AAC audio or with audio disabled | After a drop, looks for buffered footage on the camera and uses it if it matches what go2rtc already received. Each attempt can take up to eight seconds. |
| `talksocket` | On | TCP with `backchannel=1` | Opens an extra connection while the speaker is active so a failure on that socket leaves the preview running. |
| `talkrate` | Camera-advertised rate | `backchannel=1` | Requests a speaker sample rate in Hz. Use an integer from `8000` to `48000`, such as `talkrate:8000`. |

For example, `?audio=1&options=quickack,refetch:false` turns on QUICKACK and turns off refetch.

### Sharing a TCP connection

Sharing is experimental. A socket failure can interrupt all profiles in its group. Set `options=sharedtcp:0` on the sources you want to share one TCP socket. Group numbers range from 0 to 255 and are local to each camera address, port, and login. Bare `sharedtcp` and `sharedtcp:true` select group 0. Omit the option or use `sharedtcp:false` for a dedicated connection.

For a dual-lens camera, assign both wide profiles to group 0 and both tele profiles to group 1. Each lens keeps its own socket for recording and detection:

| Profile | Camera channel | URL option |
| --- | --- | --- |
| Wide main and sub | `channel=0` | `options=sharedtcp:0` |
| Tele main and sub | `channel=1` | `options=sharedtcp:1` |

To group by profile instead, assign both main streams to group 0 and both substreams to group 1. History requests, duplicate profiles, and profiles reopening while siblings still use the old connection use separate sockets.

## Behavior

- Multiple configured sources retain go2rtc's ordered codec matching. A later H.264 source can serve a consumer that does not negotiate HEVC. Setting `video=0` prevents a source from satisfying video.
- go2rtc opens the camera stream when a viewer or recorder needs it. It closes the stream and talkback when the last client leaves. A shared connection stays open while another stream uses it.
- Cameras limit how many streams they serve at once. If the camera refuses another stream, check whether the Reolink app or another recorder is already connected.
- A Baichuan login rejected with status 407 pauses retries for that camera and credential, starting at 15 seconds and doubling up to five minutes. A successful login clears the backoff.
- Failed TCP connections retry at most once per second per endpoint for the first three minutes, then back off up to 15 seconds. A successful TCP connection clears the backoff.
- Enabled audio must start within 10 seconds. A profile reconnects after 15 seconds without a valid audio frame. It also reconnects after a 60-second window below 75% of the advertised audio clock.
- If video remains more than one second ahead of AAC across two distinct keyframes, the source reconnects. Valid video continues until the reconnect.
- After damaged video, go2rtc waits for a keyframe so the decoder can start again. It reconnects if recovery fails or picture timestamps stop advancing.
- H.264 setup includes the camera's decoder parameters even if the startup keyframe lists them out of order. When the keyframe identifies a matching pair, go2rtc advertises that pair first. If an inter frame carries unfamiliar parameters, go2rtc waits for a compatible keyframe before forwarding video again.
- During media recovery, video profiles configured with `audio=0` can recover timestamp gaps up to 60 seconds after two validated keyframes with matching codec settings. Audio-enabled profiles keep the 30-second clock limit. This recovery does not synchronize audio from a separate source.
- go2rtc starts streaming without waiting for model, firmware, and capability queries. Their results are available in diagnostics. Malformed or oversized replies can close the connection.
- go2rtc paces queued talkback audio and releases the speaker after five seconds of inactivity. Audible quality, echo, and client UI behavior remain experimental.

## Diagnostics

While the stream is active, open `/api/streams?src=camera` on the go2rtc API, replacing `camera` with your stream name. Find the `reolink` object under `producers`. Its counters start at zero for each producer generation.

- `boundary_adjustments` counts I-frame boundaries that differ from declared sizes. This includes padding repairs.
- `short_video_units` counts shortened I-frame units detected by the parser, including during startup.
- `video_resyncs` counts successful returns to synchronized video.
- `refetch_attempts` counts tries to fetch buffered camera footage. `refetch_resumes` counts attempts accepted for replay after go2rtc verifies where the footage fits. `refetch_enabled` shows when the source can use this recovery path.

A shortened frame can count in both `boundary_adjustments` and `short_video_units`. For troubleshooting, include the `reolink` object, the camera model and firmware, and the affected profile. For VAAPI failures, include the GPU and driver versions and redacted Frigate and go2rtc logs around the first error.

### Intel VAAPI detection

Intel hardware decoding failed on two D340P doorbell substreams in one report. Software decoding worked on the same Intel N100 with the iHD driver and FFmpeg 8.0. If you see the same error, try software decoding and include the details under [Diagnostics](#diagnostics) in your report. [Report](https://github.com/AlexxIT/go2rtc/pull/2413#issuecomment-7476115471)

## Unsupported (so far)

- WAN or cloud P2P, relay, NAT traversal, and UPnP
- Battery-camera wake and cloud lifecycles
- PTZ, presets, lights, sirens, camera settings, and event APIs. Existing ONVIF or camera integrations remain separate
- Automatic RTSP, RTMP, HTTP-FLV, or FFmpeg fallback

## Security and limits

- Use only on a trusted network. Baichuan does not authenticate the camera before login negotiation. It may select an unencrypted session.
- A hostile broadcast-domain peer can impersonate a camera during UID discovery and attempt offline password guessing.
- Keep credentials in environment substitutions.
- Baichuan login requires MD5. Go's FIPS-only mode (`GODEBUG=fips140=only`) disables this source.
- Media frames are limited to 16 MiB. Recovery searches bounded windows. These limits have no URL options.

## Thanks

- Thanks to quenthal for suggesting that talkback use the preview connection. [PR discussion](https://github.com/AlexxIT/go2rtc/pull/2413#issuecomment-5281069771)
- Thanks to etvanp for reporting and retesting the fix for larger Baichuan login replies. [PR discussion](https://github.com/AlexxIT/go2rtc/pull/2413#issuecomment-6166552776)
- Thanks to mhoogenbosch for the reports and patches that informed talkback session isolation and pacing, ADPCM block sizing, browser audio resampling, muted-microphone handling, and speaker detection. [Original report](https://github.com/AlexxIT/go2rtc/pull/2413#issuecomment-6727321058) · [Speaker detection](https://github.com/AlexxIT/go2rtc/pull/2413#issuecomment-7432594583)
- Thanks to gjas24 for testing camera support and sharing the H.264 workaround for WebRTC talkback. [PR discussion](https://github.com/AlexxIT/go2rtc/pull/2413#issuecomment-6862976195)
- Thanks to benbraun for the reports and patches that informed login cooldown, defensive session cleanup, username masking and optional TCP sharing. [PR discussion](https://github.com/AlexxIT/go2rtc/pull/2413#issuecomment-7046803787)
- Thanks to privatecoder for highlighting the need to finish closing a shared TCP connection before reopening its group. [Related work](https://github.com/privatecoder/go2rtc/commit/f1557fba)
- Thanks to MaximVB86 for testing the RLC-823S2 and Video Doorbell PoE and reporting the Intel VAAPI issue. [PR discussion](https://github.com/AlexxIT/go2rtc/pull/2413#issuecomment-7095339748)
- Thanks to mvb1986 for retesting Intel VAAPI decoding and comparing native and camera RTSP captures. [PR discussion](https://github.com/AlexxIT/go2rtc/pull/2413#issuecomment-7476115471)
- Thanks to jeremija for sharing an E1 Pro audio filter and reporting an issue starting the filtered stream. [Audio filter](https://github.com/AlexxIT/go2rtc/pull/2413#issuecomment-7453243553) · [Startup report](https://github.com/AlexxIT/go2rtc/pull/2413#issuecomment-7652817432)
- Thanks to Xploder for long-running E1 Zoom Wi-Fi testing. [PR discussion](https://github.com/AlexxIT/go2rtc/pull/2413#issuecomment-6359522728)
