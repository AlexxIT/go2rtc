# HKSV testing

Run the candidate on the same network as the Apple home hub. Use a separate config and a new accessory identity. Do not copy production pairing data.

1. Add an H264 camera in Apple Home. Check the preview and live view.
2. Select **Stream & Allow Recording**. Trigger motion, wait for a clip, and play it. Check the start of the clip for pre-roll and timestamp jumps.
3. Repeat with ONVIF and pixel motion. For API motion, verify a missing or incorrect token cannot change the state.
4. Check a camera that uses a low-resolution live stream and a separate recording stream. Test with and without compatible AAC-LC audio.
5. Turn the camera off in Home and verify snapshots and recording stop. Turn it back on and check that pairing survives a go2rtc restart.

Go tests cover the recording protocol and use local fixtures. Set `GO2RTC_TEST_FFMPEG` to an FFmpeg executable to include the generated-video motion test. These tests do not replace testing with a real home hub. Remove camera credentials and pairing data from logs before sharing them.
