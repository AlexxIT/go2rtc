# H.264 fixtures

The raw streams are Annex B. Each JSON file records the original MP4 packets in decoding order, with PTS, DTS, duration and sync flags in a 90 kHz timescale. These fixtures were generated with FFmpeg 8 and libx264.

| Fixture | Raster | Profile | Pictures | Extra x264 parameters |
|---|---|---|---:|---|
| baseline | 96x64 | baseline | 14 | `bframes=0:sps-id=0` |
| main | 112x72 | main | 15 | `bframes=2:b-adapt=0:b-pyramid=none:sps-id=3` |
| high | 128x80 | high | 20 | `bframes=3:b-adapt=0:b-pyramid=normal:sps-id=9` |
| hrd | 96x64 | high | 14 | `bframes=3:b-adapt=0:b-pyramid=normal:sps-id=2:nal-hrd=cbr:force-cfr=1` |
| resize | 144x96 | baseline | 8 | `bframes=0:sps-id=0` |
| alt | 96x64 | baseline | 8 | `bframes=0:sps-id=5` |

Use the corresponding row to set `SIZE`, `PROFILE`, `COUNT` and `PARAMS`.

```sh
ffmpeg -f lavfi -i "testsrc2=size=$SIZE:rate=25" -frames:v "$COUNT" \
  -c:v libx264 -preset fast -threads 1 -profile:v "$PROFILE" \
  -x264-params "aud=1:slices=2:keyint=9:min-keyint=9:scenecut=0:$PARAMS" \
  -video_track_timescale 90000 input.mp4
ffmpeg -i input.mp4 -map 0:v:0 -c copy -bsf:v h264_mp4toannexb -f h264 fixture.h264
ffprobe -v error -select_streams v:0 -show_packets -show_streams \
  -show_entries packet=pts,dts,duration,flags:stream=profile,width,height,time_base \
  -of json input.mp4 > fixture.json
```

For `baseline` and `high`, add `-vf 'setpts=N+floor(N/3)' -fps_mode vfr` to make the frame rate variable. For `hrd`, add `-b:v 96k -minrate 96k -maxrate 96k -bufsize 192k`. The tests add a wrapped RTP clock origin, simulate packet loss, and reuse the IDs in `baseline` and `resize` to exercise resolution changes.

Set `GO2RTC_MP4_FFPROBE=1` with FFmpeg and ffprobe on PATH to enable the independent packet inspection and decoded-frame SHA-256 checks.
