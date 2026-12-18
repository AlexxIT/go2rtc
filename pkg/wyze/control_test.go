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
		{"hflip", func(c *Client) error { return c.SetHorizontalFlip(true) }, KCmdSetHFlip, []byte{0, 0, 0, 0, 1, 0}},
		{"vflip", func(c *Client) error { return c.SetVerticalFlip(true) }, KCmdSetVFlip, []byte{0, 0, 0, 0, 0, 1}},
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
	}
	for _, tt := range tests {
		if tt.err == nil {
			t.Errorf("%s: err = nil, want error", tt.name)
		}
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

func TestSetResolutionDoorbellV1Auto(t *testing.T) {
	tests := []struct {
		quality   byte
		frameSize byte // byte 18 of K10052 is frameSize+1
		bitrate   uint16
	}{
		{0, 3 + 1, 0xB4}, // auto: fixed WYZEDB3 pair
		{FrameSize360P, FrameSize360P + 1, BitrateSD}, // explicit quality passes through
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
