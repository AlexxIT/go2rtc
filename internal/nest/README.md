# Google Nest

[`new in v1.6.0`](https://github.com/AlexxIT/go2rtc/releases/tag/v1.6.0)

For simplicity, it is recommended to connect the Nest/WebRTC camera to the [Home Assistant](../hass/README.md). 
But if you can somehow get the below parameters, Nest/WebRTC source will work without Home Assistant.

```yaml
streams:
  nest-doorbell: nest:?client_id=***&client_secret=***&refresh_token=***&project_id=***&device_id=***
```

## Direct LAN streaming

Use `nest:local/<name>` to stream H.264 video and Opus audio directly from a
Nest camera, doorbell or display. Google Home’s Foyer API handles session setup.

```yaml
nest:
  local:
    doorbell:
      bind: 192.168.1.10
      camera: 192.168.1.20
      device_id: "<Google Home device ID>"
      stream_id: "<camera stream device ID>"
      token_file: /run/secrets/google-home-token
      profile: auto

streams:
  front_door: nest:local/doorbell
```

- `bind` and `camera`: the private IPv4 addresses of go2rtc and the camera.
  The camera must support direct WebRTC over UDP.
- `device_id` and `stream_id`: the Google Home IDs used by
  `SendCameraViewIntent` and `JoinStream`, respectively.
- `token_file`: a private file containing the raw Google Home access token.
  Refresh it before expiry. go2rtc reads it on each request.
- `profile`: use `auto` (default) or select `legacy` or `modern`.
