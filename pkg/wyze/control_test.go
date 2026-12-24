package wyze

import (
	"bytes"
	"encoding/binary"
	"errors"
	"net"
	"testing"
	"time"

	"github.com/AlexxIT/go2rtc/pkg/tutk"
)

// recordingConn is a transport mock that captures the last IOCtrl write and can
// optionally block WriteAndWaitIOCtrl to exercise per-opcode serialization.
type recordingConn struct {
	lastWrite []byte
	started   chan struct{} // signalled when a wait begins (nil = don't block)
	release   chan struct{} // wait returns after this closes
}

func (r *recordingConn) WriteIOCtrl(payload []byte) error {
	r.lastWrite = payload
	return nil
}

func (r *recordingConn) WriteAndWaitIOCtrl(payload []byte, _ func([]byte) bool, _ time.Duration) ([]byte, error) {
	r.lastWrite = payload
	if r.started != nil {
		r.started <- struct{}{}
		<-r.release
	}
	return nil, nil
}

func (r *recordingConn) AVClientStart(time.Duration) error                         { return nil }
func (r *recordingConn) AVRecvFrameData() (*tutk.Packet, error)                    { return nil, nil }
func (r *recordingConn) AVSendAudioData(byte, []byte, uint32, uint32, uint8) error { return nil }
func (r *recordingConn) AVServStart() error                                        { return nil }
func (r *recordingConn) AVServStop() error                                         { return nil }
func (r *recordingConn) IsBackchannelReady() bool                                  { return false }
func (r *recordingConn) HasTwoWayStreaming() bool                                  { return false }
func (r *recordingConn) RemoteAddr() net.Addr                                      { return nil }
func (r *recordingConn) SetDeadline(time.Time) error                               { return nil }
func (r *recordingConn) Close() error                                              { return nil }

// TestControlPayloads pins each command's opcode and payload bytes. Opcodes are
// the ground-truth values cross-referenced against wyzecam/tutk_protocol.py.
func TestControlPayloads(t *testing.T) {
	tests := []struct {
		name    string
		call    func(*Client) error
		code    uint16
		payload []byte
	}{
		{"night_vision", func(c *Client) error { return c.SetNightVision(3) }, KCmdSetNightVision, []byte{3}},
		{"ir_led", func(c *Client) error { return c.SetIRLED(2) }, KCmdSetIRLED, []byte{2}},
		{"spotlight_on", func(c *Client) error { return c.SetSpotlight(true) }, KCmdSetSpotlight, []byte{1}},
		{"spotlight_off", func(c *Client) error { return c.SetSpotlight(false) }, KCmdSetSpotlight, []byte{2}},
		{"siren", func(c *Client) error { return c.SetSiren(true) }, KCmdSetAlarmFlashing, []byte{1, 1}},
		{"hflip", func(c *Client) error { return c.SetHorizontalFlip(true) }, KCmdSetHFlip, []byte{0, 0, 0, 0, 2, 0}},
		{"vflip", func(c *Client) error { return c.SetVerticalFlip(true) }, KCmdSetVFlip, []byte{0, 0, 0, 0, 0, 2}},
		{"take_photo", func(c *Client) error { return c.TakePhoto() }, KCmdTakePhoto, []byte{1}},
		{"rotate_action_left", func(c *Client) error { return c.RotateByAction(1, 5) }, KCmdRotateByAction, []byte{1, 0, 5}},
		{"rotate_action_right", func(c *Client) error { return c.RotateByAction(2, 5) }, KCmdRotateByAction, []byte{2, 0, 5}},
		{"rotate_action_up", func(c *Client) error { return c.RotateByAction(3, 5) }, KCmdRotateByAction, []byte{0, 1, 5}},
		{"rotate_action_down", func(c *Client) error { return c.RotateByAction(4, 0) }, KCmdRotateByAction, []byte{0, 2, 5}},
		{"rotate_degree", func(c *Client) error { return c.RotateByDegree(10, -5, 5) }, KCmdRotateByDegree, []byte{0x0a, 0x00, 0xfb, 0xff, 0x05}},
		{"reset_rotation", func(c *Client) error { return c.ResetRotation() }, KCmdResetRotate, []byte{3}},
		{"cruise_on", func(c *Client) error { return c.SetCruise(true) }, KCmdSetCruise, []byte{1}},
		{"cruise_off", func(c *Client) error { return c.SetCruise(false) }, KCmdSetCruise, []byte{2}},
		{"motion_tracking_on", func(c *Client) error { return c.SetMotionTracking(true) }, KCmdSetMotionTrack, []byte{1}},
		{"motion_tracking_off", func(c *Client) error { return c.SetMotionTracking(false) }, KCmdSetMotionTrack, []byte{2}},
		{"status_light_on", func(c *Client) error { return c.SetStatusLight(true) }, KCmdSetStatusLight, []byte{1}},
		{"status_light_off", func(c *Client) error { return c.SetStatusLight(false) }, KCmdSetStatusLight, []byte{2}},
		{"motion_detection_on", func(c *Client) error { return c.SetMotionDetection(true) }, KCmdSetMotionAlarmNew, []byte{1, 0}},
		{"motion_detection_off", func(c *Client) error { return c.SetMotionDetection(false) }, KCmdSetMotionAlarmNew, []byte{2, 0}},
		{"motion_tagging_on", func(c *Client) error { return c.SetMotionTagging(true) }, KCmdSetMotionTagging, []byte{1}},
		{"motion_tagging_off", func(c *Client) error { return c.SetMotionTagging(false) }, KCmdSetMotionTagging, []byte{2}},
		{"bitrate", func(c *Client) error { return c.SetBitrate(0x1234) }, KCmdSetBitrate, []byte{0x34, 0x12, 0, 0, 0, 0}},
		{"bitrate_max", func(c *Client) error { return c.SetBitrate(65535) }, KCmdSetBitrate, []byte{0xff, 0xff, 0, 0, 0, 0}},
		{"fps", func(c *Client) error { return c.SetFPS(20) }, KCmdSetFPS, []byte{0, 0, 0, 20, 0, 0}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rc := &recordingConn{}
			c := &Client{conn: rc}
			if err := tt.call(c); err != nil {
				t.Fatal(err)
			}

			code, payload, ok := tutk.ParseHL(rc.lastWrite)
			if !ok {
				t.Fatalf("output is not an HL frame: %x", rc.lastWrite)
			}
			if code != tt.code {
				t.Fatalf("code = %d, want %d", code, tt.code)
			}
			if !bytes.Equal(payload, tt.payload) {
				t.Fatalf("payload = %x, want %x", payload, tt.payload)
			}
		})
	}
}

// TestPTZPositionPayload checks the non-timestamp bytes (the timestamp prefix
// is time-dependent and not asserted).
func TestPTZPositionPayload(t *testing.T) {
	rc := &recordingConn{}
	c := &Client{conn: rc}
	if err := c.SetPTZPosition(20, 180); err != nil {
		t.Fatal(err)
	}

	code, payload, ok := tutk.ParseHL(rc.lastWrite)
	if !ok {
		t.Fatalf("output is not an HL frame: %x", rc.lastWrite)
	}
	if code != KCmdSetPTZPosition {
		t.Fatalf("code = %d, want %d", code, KCmdSetPTZPosition)
	}
	if len(payload) != 7 {
		t.Fatalf("len(payload) = %d, want 7", len(payload))
	}
	if payload[4] != 20 {
		t.Fatalf("vertical = %d, want 20", payload[4])
	}
	if got := binary.LittleEndian.Uint16(payload[5:]); got != 180 {
		t.Fatalf("horizontal = %d, want 180", got)
	}
}

func TestControlValidation(t *testing.T) {
	c := &Client{conn: &recordingConn{}}
	tests := []struct {
		name string
		err  error
	}{
		{"SetNightVision(9)", c.SetNightVision(9)},
		{"SetIRLED(0)", c.SetIRLED(0)},
		{"RotateByAction(9, 1)", c.RotateByAction(9, 1)},
		{"RotateByDegree(0, 200, 1)", c.RotateByDegree(0, 200, 1)}, // vDeg outside int8
		{"SetPTZPosition(181, 0)", c.SetPTZPosition(181, 0)},       // vertical > 180
		{"SetPTZPosition(0, 360)", c.SetPTZPosition(0, 360)},       // horizontal > 359
		{"SetBitrate(0)", c.SetBitrate(0)},
		{"SetBitrate(65536)", c.SetBitrate(65536)},
		{"SetFPS(0)", c.SetFPS(0)},
		{"SetFPS(256)", c.SetFPS(256)},
		{"GetParams(nil)", func() error { _, err := c.GetParams(nil); return err }()},
	}
	for _, tt := range tests {
		if tt.err == nil {
			t.Errorf("%s: err = nil, want error", tt.name)
		}
	}
}

func TestSpotlightIntegratedLight(t *testing.T) {
	for _, model := range []string{"HL_CFL2", "HL_BC"} {
		for on, sw := range map[bool]string{true: "1", false: "2"} {
			rc := &recordingConn{}
			c := &Client{conn: rc, model: model}
			if err := c.SetSpotlight(on); err != nil {
				t.Fatal(err)
			}
			code, payload, _ := tutk.ParseHL(rc.lastWrite)
			want := `{"floodlightInfo":{"protocolVersion":"1","switchActionType":"1","switch":"` + sw + `"}}`
			if code != KCmdSetFloodlight || string(payload) != want {
				t.Errorf("%s on=%v: code %d payload %s, want %d %s", model, on, code, payload, KCmdSetFloodlight, want)
			}
		}
	}
}

func TestSpotlightV4(t *testing.T) {
	for on, want := range map[bool]string{
		true:  `{"whiteLightInfo":{"temSwitch":1}}`,
		false: `{"whiteLightInfo":{"temSwitch":2}}`,
	} {
		rc := &recordingConn{}
		c := &Client{conn: rc, model: "HL_CAM4"}
		if err := c.SetSpotlight(on); err != nil {
			t.Fatal(err)
		}
		code, payload, _ := tutk.ParseHL(rc.lastWrite)
		if code != KCmdSetWhiteLight || string(payload) != want {
			t.Errorf("on=%v: code %d payload %s, want %d %s", on, code, payload, KCmdSetWhiteLight, want)
		}
	}
}

func TestMotionDetectionOldModels(t *testing.T) {
	for _, model := range []string{"WYZEDB3", "WVOD1", "HL_WCO2", "WYZEC1"} {
		rc := &recordingConn{}
		c := &Client{conn: rc, model: model}
		if err := c.SetMotionDetection(true); err != nil {
			t.Fatal(err)
		}
		code, payload, _ := tutk.ParseHL(rc.lastWrite)
		if code != KCmdSetMotionAlarmOld || !bytes.Equal(payload, []byte{1, 0}) {
			t.Errorf("%s: code %d payload %x, want %d 0100", model, code, payload, KCmdSetMotionAlarmOld)
		}
	}
}

func TestVideoParamDoorbellV1Refused(t *testing.T) {
	rc := &recordingConn{}
	c := &Client{conn: rc, model: "WYZEDB3"}
	for name, err := range map[string]error{"bitrate": c.SetBitrate(120), "fps": c.SetFPS(20)} {
		if !errors.Is(err, ErrNotSupported) {
			t.Errorf("%s: err = %v, want %v", name, err, ErrNotSupported)
		}
	}
	if rc.lastWrite != nil {
		t.Fatalf("wrote %x, want nothing", rc.lastWrite)
	}
}

func TestGetParamsRequest(t *testing.T) {
	rc := &recordingConn{}
	c := &Client{conn: rc}
	_, _ = c.GetParams(DefaultParamIDs) // mock returns no reply; only the request is checked

	code, payload, ok := tutk.ParseHL(rc.lastWrite)
	if !ok || code != KCmdCheckCameraParams {
		t.Fatalf("code = %d ok = %v, want %d", code, ok, KCmdCheckCameraParams)
	}
	want := []byte{16, 1, 2, 3, 4, 5, 6, 7, 8, 13, 15, 21, 23, 24, 26, 47, 50}
	if !bytes.Equal(payload, want) {
		t.Fatalf("payload = %v, want %v", payload, want)
	}
}

func TestParseParams(t *testing.T) {
	js := `{"1":1,"2":3,"5":20,"13":1,"21":2}`
	got, err := parseParams(tutk.HL(KCmdCheckCameraParams+1, []byte(js)))
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != js {
		t.Fatalf("params = %s, want %s", got, js)
	}

	if _, err = parseParams(tutk.HL(KCmdCheckCameraParams+1, []byte("not json"))); err == nil {
		t.Fatal("non-JSON payload: err = nil, want error")
	}
}

func TestParseVideoParam(t *testing.T) {
	vp, err := parseVideoParam(tutk.HL(KCmdGetVideoParam+1, []byte{0x78, 0x00, 1, 20, 2, 1}))
	if err != nil {
		t.Fatal(err)
	}
	want := VideoParam{Bitrate: 120, Res: 1, FPS: 20, HorFlip: 2, VerFlip: 1}
	if *vp != want {
		t.Fatalf("video param = %+v, want %+v", *vp, want)
	}

	if _, err = parseVideoParam(tutk.HL(KCmdGetVideoParam+1, []byte{1, 2})); err == nil {
		t.Fatal("short payload: err = nil, want error")
	}
}

func TestSendControlWaitSerialization(t *testing.T) {
	rc := &recordingConn{started: make(chan struct{}), release: make(chan struct{})}
	c := &Client{conn: rc}

	go func() { _, _ = c.SendControlWait(KCmdCheckCameraInfo, KCmdCheckCameraInfo+1, nil, time.Second) }()
	<-rc.started // first wait is now in flight

	_, err := c.SendControlWait(KCmdCheckCameraInfo, KCmdCheckCameraInfo+1, nil, time.Second)
	if !errors.Is(err, ErrOpcodeSerialization) {
		t.Fatalf("err = %v, want %v", err, ErrOpcodeSerialization)
	}

	close(rc.release)
}

func TestSendControl_HLBytes(t *testing.T) {
	rc := &recordingConn{}
	c := &Client{conn: rc}
	if err := c.SendControl(10042, []byte{3}); err != nil {
		t.Fatal(err)
	}
	if want := tutk.HL(10042, []byte{3}); !bytes.Equal(rc.lastWrite, want) {
		t.Fatalf("lastWrite = %x, want %x", rc.lastWrite, want)
	}
}

func TestParsePTZPosition(t *testing.T) {
	hl := tutk.HL(KCmdGetCurCruise+1, []byte{0x01, 0x02, 0x03, 0x04, 20, 0x2c, 0x01}) // v=20 h=300
	v, h, err := parsePTZPosition(hl)
	if err != nil {
		t.Fatal(err)
	}
	if v != 20 || h != 300 {
		t.Fatalf("position = (%d, %d), want (20, 300)", v, h)
	}

	if _, _, err = parsePTZPosition(tutk.HL(KCmdGetCurCruise+1, []byte{1, 2})); err == nil {
		t.Fatal("short payload: err = nil, want error")
	}
}

func TestSetResolutionSkipsWYZEC1(t *testing.T) {
	rc := &recordingConn{}
	c := &Client{conn: rc, model: "WYZEC1"}
	if err := c.SetResolution(0); err != nil {
		t.Fatal(err)
	}
	if rc.lastWrite != nil {
		t.Fatalf("sent %x, want nothing", rc.lastWrite)
	}
}

func TestAdvertisesAudio(t *testing.T) {
	tests := []struct {
		name string
		info map[string]any
		want bool
	}{
		{"missing", nil, true},
		{"on", map[string]any{"channelRequestResult": map[string]any{"audio": "1"}}, true},
		{"off", map[string]any{"channelRequestResult": map[string]any{"audio": "0"}}, false},
		{"WYZEC1 spelling", map[string]any{"channelResquestResult": map[string]any{"audio": "0"}}, false},
		{"no audio field", map[string]any{"channelRequestResult": map[string]any{}}, true},
	}
	for _, tt := range tests {
		if got := advertisesAudio(tt.info); got != tt.want {
			t.Errorf("%s: got %v, want %v", tt.name, got, tt.want)
		}
	}
}

func TestSetResolutionDoorbellV1(t *testing.T) {
	tests := []struct {
		quality   byte
		frameSize byte // byte 18 of K10052 is frameSize+1
		bitrate   uint16
	}{
		{0, 2 + 1, BitrateMax},             // 1728x1296
		{FrameSize360P, 3 + 1, 0x78},       // 640x480
		{FrameSize720P, 2 + 1, BitrateMax}, // other qualities pass through
	}
	for _, tt := range tests {
		rc := &recordingConn{}
		c := &Client{conn: rc, model: "WYZEDB3"}
		if err := c.SetResolution(tt.quality); err != nil {
			t.Fatal(err)
		}
		if got := rc.lastWrite[18]; got != tt.frameSize {
			t.Errorf("quality %d: frameSize byte = %d, want %d", tt.quality, got, tt.frameSize)
		}
		if got := binary.LittleEndian.Uint16(rc.lastWrite[16:]); got != tt.bitrate {
			t.Errorf("quality %d: bitrate = %#x, want %#x", tt.quality, got, tt.bitrate)
		}
	}
}

func TestParseIRGroups(t *testing.T) {
	for _, tt := range []struct {
		payload []byte
		want    IRGroups
	}{
		{[]byte{2, 1, 1, 2, 2}, IRGroups{Far: true}},
		{[]byte{2, 1, 2, 2, 1}, IRGroups{Near: true}},
		{[]byte{2, 1, 2, 2, 2}, IRGroups{}},
	} {
		got, err := parseIRGroups(tutk.HL(KCmdGetIRGroups+1, tt.payload))
		if err != nil || *got != tt.want {
			t.Errorf("%v = %+v, %v, want %+v", tt.payload, got, err, tt.want)
		}
	}
	if _, err := parseIRGroups(tutk.HL(KCmdGetIRGroups+1, []byte{1, 1, 1})); !errors.Is(err, ErrNotSupported) {
		t.Errorf("one group: err = %v, want ErrNotSupported", err)
	}
	for _, short := range [][]byte{nil, {2, 1, 1}} {
		if _, err := parseIRGroups(tutk.HL(KCmdGetIRGroups+1, short)); err == nil || errors.Is(err, ErrNotSupported) {
			t.Errorf("short payload %v: err = %v, want a plain error", short, err)
		}
	}
}

func TestSetIRGroups(t *testing.T) {
	rc := &recordingConn{}
	c := &Client{conn: rc}
	if err := c.SetIRGroups(false, true); err == nil {
		t.Error("no reply: err = nil, want error")
	}
	if want := tutk.HL(KCmdSetIRGroups, []byte{2, 1, 2, 2, 1}); !bytes.Equal(rc.lastWrite, want) {
		t.Errorf("sent %x, want %x", rc.lastWrite, want)
	}
}

func TestNightTrigger(t *testing.T) {
	for _, v := range []byte{NightTriggerDusk, NightTriggerDark} {
		if got, err := parseNightTrigger(tutk.HL(KCmdGetAutoSwitchNightType+1, []byte{v})); err != nil || got != v {
			t.Errorf("parse %d = %d, %v", v, got, err)
		}
	}
	if _, err := parseNightTrigger(tutk.HL(KCmdGetAutoSwitchNightType+1, []byte{0})); !errors.Is(err, ErrNotSupported) {
		t.Errorf("value 0: err = %v, want ErrNotSupported", err)
	}
	if _, err := parseNightTrigger(tutk.HL(KCmdGetAutoSwitchNightType+1, nil)); err == nil || errors.Is(err, ErrNotSupported) {
		t.Errorf("empty payload: err = %v, want a plain error", err)
	}

	rc := &recordingConn{}
	c := &Client{conn: rc}
	if err := c.SetNightTrigger(NightTriggerDark); err == nil {
		t.Error("no reply: err = nil, want error")
	}
	if want := tutk.HL(KCmdSetAutoSwitchNightType, []byte{2}); !bytes.Equal(rc.lastWrite, want) {
		t.Errorf("sent %x, want %x", rc.lastWrite, want)
	}
	rc.lastWrite = nil
	if err := c.SetNightTrigger(3); err == nil || rc.lastWrite != nil {
		t.Errorf("value 3: err = %v, sent %x", err, rc.lastWrite)
	}
}

func TestParseCruisePoints(t *testing.T) {
	hl := tutk.HL(KCmdGetCruisePoints+1, []byte{2, 10, 90, 0, 10, 20, 0x0e, 0x01, 30}) // (10,90,10) (20,270,30)
	got, err := parseCruisePoints(hl)
	if err != nil {
		t.Fatal(err)
	}
	want := []CruisePoint{{10, 90, 10}, {20, 270, 30}}
	if len(got) != 2 || got[0] != want[0] || got[1] != want[1] {
		t.Fatalf("points = %+v, want %+v", got, want)
	}
	if _, err = parseCruisePoints(tutk.HL(KCmdGetCruisePoints+1, []byte{2, 10, 90, 0})); err == nil {
		t.Fatal("short payload: err = nil, want error")
	}
}

func TestSetCruisePoints(t *testing.T) {
	rc := &recordingConn{}
	c := &Client{conn: rc}
	if err := c.SetCruisePoints([]CruisePoint{{Vertical: 10, Horizontal: 270}, {Vertical: 20, Horizontal: 90, Time: 30}}); err != nil {
		t.Fatal(err)
	}
	code, payload, _ := tutk.ParseHL(rc.lastWrite)
	want := []byte{2, 10, 0x0e, 0x01, 10, 20, 90, 0, 30}
	if code != KCmdSetCruisePoints || !bytes.Equal(payload, want) {
		t.Fatalf("code %d payload %v, want %d %v", code, payload, KCmdSetCruisePoints, want)
	}
	if err := c.SetCruisePoints([]CruisePoint{{Vertical: 200}}); err == nil {
		t.Fatal("vertical 200: err = nil, want error")
	}
}
