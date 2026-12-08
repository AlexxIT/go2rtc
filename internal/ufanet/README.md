# Ufanet / UCAMS

The `ufanet` source discovers live cameras in a Ufanet account, including
direct and shared intercoms and standalone UCAMS cameras.

```yaml
ufanet:
  accounts:
    home:
      contract: "${UFANET_CONTRACT}"
      password: "${UFANET_PASSWORD}"
      # ffmpeg: true
```

Set the environment variables for the go2rtc process. Use a distinct alias for
each account. Set `ffmpeg: true` for an account whose HLS segments require FFmpeg.

Start go2rtc with a writable configuration file. Open **Add → Ufanet / UCAMS**,
check the camera list and select **Add all cameras**.
The list comes from `GET /api/ufanet` and accepts an optional `account` query
parameter. Each entry supplies an ID and a stable source of the form
`ufanet://home/<camera-ref>`. The web UI registers each selected source with the
standard streams API and reports successful, existing and failed registrations.

The source obtains a fresh UCAMS live URL each time go2rtc connects. Account and
UCAMS access tokens are reused while valid. Settings keep the account credentials
separate from stream source strings.
