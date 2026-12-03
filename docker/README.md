# Docker

Images are built automatically via [GitHub Actions](https://github.com/AlexxIT/go2rtc/actions) and published on [Docker Hub](https://hub.docker.com/r/alexxit/go2rtc) and [GitHub Container Registry](https://github.com/AlexxIT/go2rtc/pkgs/container/go2rtc).

## Versions

- `alexxit/go2rtc:latest` - latest release based on `alpine` (`amd64`, `386`, `arm/v6`, `arm/v7`, `arm64`, `riscv64`) with support for hardware transcoding for Intel iGPU and Raspberry
- `alexxit/go2rtc:latest-slim` - minimal release based on `alpine` (same architectures as `latest`) without FFmpeg, Python and hardware drivers
- `alexxit/go2rtc:latest-hardware` - latest release based on `debian 13` (`amd64`) with support for hardware transcoding for Intel iGPU, AMD GPU and NVIDIA GPU
- `alexxit/go2rtc:latest-rockchip` - latest release based on `debian 12` (`arm64`) with support for hardware transcoding for Rockchip RK35xx
- `alexxit/go2rtc:master` - latest unstable version based on `alpine`
- `alexxit/go2rtc:master-slim` - latest unstable version of the slim image
- `alexxit/go2rtc:master-hardware` - latest unstable version based on `debian 13` (`amd64`)
- `alexxit/go2rtc:master-rockchip` - latest unstable version based on `debian 12` (`arm64`)

## Docker compose

```yaml
services:
  go2rtc:
    image: alexxit/go2rtc
    network_mode: host       # important for WebRTC, HomeKit, UDP cameras
    privileged: true         # only for FFmpeg hardware transcoding
    restart: unless-stopped  # autorestart on fail or config change from WebUI
    environment:
      - TZ=Atlantic/Bermuda  # timezone in logs
    volumes:
      - "~/go2rtc:/config"   # folder for go2rtc.yaml file (edit from WebUI)
```

## Extra UI

Mount a local directory with static HTML/JS files to `/ui` (read-only). go2rtc serves those files at `http://<host>:1984/ui/`.

```yaml
services:
  go2rtc:
    image: alexxit/go2rtc
    volumes:
      - "~/go2rtc:/config"
      - "./my-ui:/ui:ro"
```

No extra configuration is required. To use a different host path than `./my-ui`, change the left side of the bind mount; to use a different path inside the container than `/ui`, set `ui.dir` in `go2rtc.yaml` to match.

## Basic Deployment

```bash
docker run -d \
  --name go2rtc \
  --network host \
  --privileged \
  --restart unless-stopped \
  -e TZ=Atlantic/Bermuda \
  -v ~/go2rtc:/config \
  alexxit/go2rtc
```

## Slim Deployment

The slim image contains only go2rtc and a minimal Alpine environment without FFmpeg, Python or hardware drivers.

Additional Alpine packages can be installed at container startup using the `APK_PACKAGES` environment variable.

```yaml
services:
  go2rtc:
    image: alexxit/go2rtc:latest-slim
    network_mode: host
    restart: unless-stopped
    environment:
      - TZ=Atlantic/Bermuda
      - APK_PACKAGES=ffmpeg curl
    volumes:
      - "~/go2rtc:/config"
```

Examples of optional packages:

- `ffmpeg` - audio and video transcoding
- `ffplay` - audio playback
- `python3 py3-pip` - Python scripts
- `bash curl jq` - shell scripting and HTTP requests
- `ffmpeg libva-intel-driver` - hardware transcoding for older Intel GPUs
- `ffmpeg intel-media-driver` - hardware transcoding for newer Intel GPUs
- `ffmpeg mesa-va-gallium` - hardware transcoding for AMD GPUs
- `font-droid` - FFmpeg drawtext filter
- `alsa-plugins-pulse` - ALSA PulseAudio support

For Intel and AMD hardware transcoding, expose the GPU devices to the container:

```yaml
devices:
  - /dev/dri:/dev/dri
```

Downloaded APK packages are cached in `/config/.apk-cache` and can be reused when the container is recreated. Package installation requires root permissions, a writable filesystem and may require Internet access. Omit `APK_PACKAGES` if no additional packages are needed.

## Deployment with GPU Acceleration

```bash
docker run -d \
  --name go2rtc \
  --network host \
  --privileged \
  --restart unless-stopped \
  -e TZ=Atlantic/Bermuda \
  --gpus all \
  -v ~/go2rtc:/config \
  alexxit/go2rtc:latest-hardware
```