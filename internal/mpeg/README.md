# MPEG

This module groups MPEG-1 and MPEG-2 formats, including MP3 audio, as well as AAC in ADTS.
MP4 and fragmented MP4 (fMP4) are handled by the separate [mp4](../mp4/README.md) module.

This module provides an [HTTP API](../api/README.md) for:
 
- Streaming output in `mpegts` format.
- Streaming output in `adts` format.
- Streaming ingest in `mpegts` format.

## MPEG-TS Server

```shell
ffplay http://localhost:1984/api/stream.ts?src=camera1
```

## ADTS Server

```shell
ffplay http://localhost:1984/api/stream.aac?src=camera1
```

## Streaming ingest

```shell
ffmpeg -re -i BigBuckBunny.mp4 -c copy -f mpegts http://localhost:1984/api/stream.ts?dst=camera1
```
