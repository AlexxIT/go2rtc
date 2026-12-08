# HomeKit Secure Video

This package implements a HomeKit camera with recording, HDS sessions, and a keyframe-aligned fMP4 prebuffer.

- [Configure HomeKit Secure Video](../../internal/homekit/README.md#homekit-secure-video)
- [Build an accessory from an RTSP stream](example/main.go)
- [Check recording in Apple Home](../../internal/homekit/HKSV_ACCEPTANCE.md)

Recording and HDS code is adapted from [Mo3he/go2rtc](https://github.com/Mo3he/go2rtc/tree/bfa6ac4b1639450160c5edaf622fd099373cb9a0) and [Sergei Krashevich's HKSV work](https://github.com/skrashevich/go2rtc/commit/ab27a042). See the [MIT license](../../LICENSE).
