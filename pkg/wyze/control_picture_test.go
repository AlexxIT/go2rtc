package wyze

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/AlexxIT/go2rtc/pkg/tutk"
)

// replyConn answers each wait with reply and keeps every write.
type replyConn struct {
	recordingConn
	reply  []byte
	writes [][]byte
}

func (r *replyConn) WriteIOCtrl(payload []byte) error {
	r.writes = append(r.writes, payload)
	return nil
}

func (r *replyConn) WriteAndWaitIOCtrl(payload []byte, _ func([]byte) bool, _ time.Duration) ([]byte, error) {
	r.writes = append(r.writes, payload)
	return r.reply, nil
}

func TestPicturePayloads(t *testing.T) {
	tests := []struct {
		name    string
		call    func(*Client) error
		code    uint16
		payload []byte
	}{
		{"time_on", func(c *Client) error { return c.SetTimeWatermark(true) }, 10072, []byte{1}},
		{"time_off", func(c *Client) error { return c.SetTimeWatermark(false) }, 10072, []byte{2}},
		{"logo_off", func(c *Client) error { return c.SetLogoWatermark(false) }, 10076, []byte{2}},
		{"record_sound_on", func(c *Client) error { return c.SetRecordSound(true) }, 10332, []byte{1}},
		{"sound_detection_off", func(c *Client) error { return c.SetSoundDetection(false) }, 10256, []byte{2, 0}},
	}
	for _, tt := range tests {
		rc := &recordingConn{}
		if err := tt.call(&Client{conn: rc}); err != nil {
			t.Fatalf("%s: %v", tt.name, err)
		}
		if code, payload, _ := tutk.ParseHL(rc.lastWrite); code != tt.code || !bytes.Equal(payload, tt.payload) {
			t.Errorf("%s: K%d %x, want K%d %x", tt.name, code, payload, tt.code, tt.payload)
		}
	}
}

func TestSensitivityKeepsState(t *testing.T) {
	// The camera's on or off state is written back with the sensitivity.
	for _, tt := range []struct {
		reply string
		call  func(*Client) error
		want  []byte
		code  uint16
	}{
		{`{"13":1}`, func(c *Client) error { return c.SetMotionSensitivity(50) }, []byte{1, 127}, 10206},
		{`{"13":"2"}`, func(c *Client) error { return c.SetMotionSensitivity(100) }, []byte{2, 255}, 10206},
		{`{"15":1}`, func(c *Client) error { return c.SetSoundSensitivity(1) }, []byte{1, 2}, 10256},
	} {
		rc := &replyConn{reply: tutk.HL(KCmdCheckCameraParams+1, []byte(tt.reply))}
		if err := tt.call(&Client{conn: rc, model: "HL_CAM4"}); err != nil {
			t.Fatal(err)
		}
		if len(rc.writes) != 2 {
			t.Fatalf("%d writes, want the read and the set", len(rc.writes))
		}
		if code, payload, _ := tutk.ParseHL(rc.writes[1]); code != tt.code || !bytes.Equal(payload, tt.want) {
			t.Errorf("K%d %x, want K%d %x", code, payload, tt.code, tt.want)
		}
	}

	rc := &replyConn{reply: tutk.HL(KCmdCheckCameraParams+1, []byte(`{}`))}
	if err := (&Client{conn: rc}).SetMotionSensitivity(50); !errors.Is(err, ErrNotSupported) || len(rc.writes) != 1 {
		t.Errorf("no state: err = %v after %d writes", err, len(rc.writes))
	}
	if err := (&Client{conn: rc, model: "WYZEDB3"}).SetMotionSensitivity(50); !errors.Is(err, ErrNotSupported) {
		t.Errorf("WYZEDB3: %v", err)
	}
	if err := (&Client{conn: rc}).SetMotionSensitivity(101); err == nil {
		t.Error("101 percent accepted")
	}
}

func TestLight(t *testing.T) {
	read := func(model, reply string) (string, uint16, error) {
		rc := &replyConn{reply: tutk.HL(0, []byte(reply))}
		info, err := (&Client{conn: rc, model: model}).GetLight()
		if err != nil {
			return "", 0, err
		}
		code, _, _ := tutk.ParseHL(rc.writes[0])
		b, _ := json.Marshal(info)
		return string(b), code, nil
	}
	for _, tt := range []struct {
		model, reply, want string
		code               uint16
	}{
		{"HL_CFL2", `{"floodlightInfo":{"switch":"1","brightness":"204","sirenLightFlash":"2"}}`,
			`{"on":true,"brightness":80,"flash_with_siren":false}`, 10788},
		// The K10788 level is 1 to 255; the Wyze app shows 78 as 30% and
		// 100 as 39%.
		{"HL_BC", `{"floodlightInfo":{"brightness":"78"}}`, `{"brightness":30}`, 10788},
		{"HL_BC", `{"floodlightInfo":{"brightness":"100"}}`, `{"brightness":39}`, 10788},
		{"HL_BC", `{"floodlightInfo":{"brightness":"255"}}`, `{"brightness":100}`, 10788},
		{"HL_BC", `{"floodlightInfo":{"brightness":"1"}}`, `{"brightness":1}`, 10788},
		{"HL_BC", `{"floodlightInfo":{"brightness":"0"}}`, `{}`, 10788},
		{"HL_BC", `{"floodlightInfo":{"brightness":"256"}}`, `{}`, 10788},
		{"HL_CAM4", `{"whiteLightInfo":{"realSwitch":2,"brightness":50}}`, `{"on":false,"brightness":50}`, 10820},
		{"HL_BC", `{}`, `{}`, 10788},
	} {
		got, code, err := read(tt.model, tt.reply)
		if err != nil || got != tt.want || code != tt.code {
			t.Errorf("%s: %s K%d %v, want %s K%d", tt.model, got, code, err, tt.want, tt.code)
		}
	}
	if _, _, err := read("HL_PAN3", `{}`); !errors.Is(err, ErrNotSupported) {
		t.Errorf("HL_PAN3: %v", err)
	}

	// Every percent that is set reads back as itself.
	for percent := 1; percent <= 100; percent++ {
		rc := &replyConn{}
		if err := (&Client{conn: rc, model: "HL_BC"}).SetLight(LightInfo{Brightness: &percent}); err != nil {
			t.Fatal(err)
		}
		_, payload, _ := tutk.ParseHL(rc.writes[0])
		want := fmt.Sprintf(`{"brightness":%d}`, percent)
		if got, _, err := read("HL_BC", string(payload)); err != nil || got != want {
			t.Errorf("set %d%%: wrote %s, read back %s %v", percent, payload, got, err)
		}
	}

	bright, flash := 40, true
	rc := &replyConn{}
	if err := (&Client{conn: rc, model: "HL_BC"}).SetLight(LightInfo{Brightness: &bright, FlashWithSiren: &flash}); err != nil {
		t.Fatal(err)
	}
	for i, want := range []string{
		`{"floodlightInfo":{"protocolVersion":"1","brightness":"102"}}`,
		`{"floodlightInfo":{"protocolVersion":"1","sirenLightFlash":"1"}}`,
	} {
		if code, payload, _ := tutk.ParseHL(rc.writes[i]); code != KCmdSetFloodlight || string(payload) != want {
			t.Errorf("write %d: K%d %s, want %s", i, code, payload, want)
		}
	}
	if err := (&Client{conn: rc, model: "HL_CAM4"}).SetLight(LightInfo{Brightness: &bright}); !errors.Is(err, ErrNotSupported) {
		t.Errorf("HL_CAM4 brightness: %v", err)
	}
}
