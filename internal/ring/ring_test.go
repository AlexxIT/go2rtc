package ring

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/AlexxIT/go2rtc/internal/app"
)

func TestSaveRefreshToken(t *testing.T) {
	configPath := app.ConfigPath
	t.Cleanup(func() { app.ConfigPath = configPath })
	app.ConfigPath = filepath.Join(t.TempDir(), "go2rtc.yaml")

	const before = `# comment
api:
  listen: ":1984"
streams:
  single: ring:?device_id=1&refresh_token=old
  list:
    - ring:?device_id=2&refresh_token=old&snapshot
    - ffmpeg:list#audio=opus
  other: ring:?device_id=3&refresh_token=another
  camera: rtsp://192.168.1.2/?refresh_token=old
`
	if err := os.WriteFile(app.ConfigPath, []byte(before), 0600); err != nil {
		t.Fatal(err)
	}

	saveRefreshToken("old", "new+/=")

	b, err := os.ReadFile(app.ConfigPath)
	if err != nil {
		t.Fatal(err)
	}

	const want = `# comment
api:
  listen: ":1984"
streams:
  single: ring:?device_id=1&refresh_token=new%2B%2F%3D
  list:
    - ring:?device_id=2&refresh_token=new%2B%2F%3D&snapshot=
    - ffmpeg:list#audio=opus
  other: ring:?device_id=3&refresh_token=another
  camera: rtsp://192.168.1.2/?refresh_token=old
`
	if string(b) != want {
		t.Fatalf("got:\n%s\nwant:\n%s", b, want)
	}
}
