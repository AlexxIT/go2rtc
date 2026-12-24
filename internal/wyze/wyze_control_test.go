package wyze

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/AlexxIT/go2rtc/internal/streams"
	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/wyze"
)

// fakeProducer satisfies core.Producer (via the embedded nil interface, whose
// methods are never called) and the control interface (explicit methods).
type fakeProducer struct {
	core.Producer
	spotlight *bool
	photo     bool
	rotDir    byte
	rotSpeed  byte
	ptzV      byte
	ptzH      uint16
	cruise    *bool
	points    []wyze.CruisePoint
	tracking  *bool
	light     *bool
	motion    *bool
	tagging   *bool
	bitrate   int
	fps       int
	paramIDs  []byte
	ir        *wyze.IRGroups
	night     byte
	picture   map[string]any
	ctrlErr   error
}

func (f *fakeProducer) SetSpotlight(on bool) error              { f.spotlight = &on; return nil }
func (f *fakeProducer) SetIRLED(byte) error                     { return nil }
func (f *fakeProducer) GetIRGroups() (*wyze.IRGroups, error)    { return f.ir, f.ctrlErr }
func (f *fakeProducer) SetNightVision(byte) error               { return nil }
func (f *fakeProducer) GetNightTrigger() (byte, error)          { return f.night, f.ctrlErr }
func (f *fakeProducer) SetNightTrigger(v byte) error            { f.night = v; return f.ctrlErr }
func (f *fakeProducer) SetSiren(bool) error                     { return nil }
func (f *fakeProducer) SetHorizontalFlip(bool) error            { return nil }
func (f *fakeProducer) SetVerticalFlip(bool) error              { return nil }
func (f *fakeProducer) TakePhoto() error                        { f.photo = true; return nil }
func (f *fakeProducer) RotateByAction(d, s byte) error          { f.rotDir, f.rotSpeed = d, s; return nil }
func (f *fakeProducer) RotateByDegree(int16, int16, byte) error { return nil }
func (f *fakeProducer) SetPTZPosition(v byte, h uint16) error   { f.ptzV, f.ptzH = v, h; return nil }
func (f *fakeProducer) ResetRotation() error                    { return nil }
func (f *fakeProducer) GetPTZPosition() (byte, uint16, error)   { return 12, 345, nil }
func (f *fakeProducer) SetCruise(on bool) error                 { f.cruise = &on; return nil }
func (f *fakeProducer) SetMotionTracking(on bool) error         { f.tracking = &on; return nil }
func (f *fakeProducer) SetStatusLight(on bool) error            { f.light = &on; return nil }
func (f *fakeProducer) SetMotionDetection(on bool) error        { f.motion = &on; return nil }
func (f *fakeProducer) SetMotionTagging(on bool) error          { f.tagging = &on; return nil }
func (f *fakeProducer) SetBitrate(v int) error                  { f.bitrate = v; return f.ctrlErr }
func (f *fakeProducer) SetFPS(v int) error                      { f.fps = v; return f.ctrlErr }
func (f *fakeProducer) SetIRGroups(far, near bool) error {
	f.ir = &wyze.IRGroups{Far: far, Near: near}
	return f.ctrlErr
}
func (f *fakeProducer) GetParams(ids []byte) (json.RawMessage, error) {
	f.paramIDs = ids
	return json.RawMessage(`{"1":1,"5":20}`), nil
}
func (f *fakeProducer) GetCruisePoints() ([]wyze.CruisePoint, error) {
	return []wyze.CruisePoint{{Vertical: 10, Horizontal: 90, Time: 10}, {Vertical: 20, Horizontal: 270, Time: 30}}, nil
}
func (f *fakeProducer) SetCruisePoints(points []wyze.CruisePoint) error {
	f.points = points
	return nil
}
func (f *fakeProducer) GetVideoParam() (*wyze.VideoParam, error) {
	return &wyze.VideoParam{Bitrate: 120, Res: 1, FPS: 20, HorFlip: 2, VerFlip: 2}, nil
}

func seedStream(t *testing.T, name string, prod core.Producer) {
	s, err := streams.New(name)
	if err != nil {
		t.Fatal(err)
	}
	s.AddProducer(prod)
	t.Cleanup(func() { streams.Delete(name) })
}

func TestHandlePOSTSpotlight(t *testing.T) {
	fake := &fakeProducer{}
	seedStream(t, "cam1", fake)

	req := httptest.NewRequest("POST", "/api/wyze/spotlight?src=cam1", strings.NewReader(`{"on":true}`))
	w := httptest.NewRecorder()
	handlePOSTSpotlight(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d", w.Code, http.StatusOK)
	}
	if fake.spotlight == nil || !*fake.spotlight {
		t.Fatalf("spotlight = %v, want true", fake.spotlight)
	}
}

func TestHandleIRGroups(t *testing.T) {
	fake := &fakeProducer{}
	seedStream(t, "ircam", fake)
	do := func(method, body string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		handleIRGroups(w, httptest.NewRequest(method, "/api/wyze/ir_groups?src=ircam", strings.NewReader(body)))
		return w
	}
	if w := do("POST", `{"far":false,"near":true}`); w.Code != http.StatusOK || *fake.ir != (wyze.IRGroups{Near: true}) {
		t.Fatalf("POST status %d, groups %+v", w.Code, fake.ir)
	}
	if w := do("GET", ""); strings.TrimSpace(w.Body.String()) != `{"far":false,"near":true}` {
		t.Fatalf("GET = %d %s", w.Code, w.Body)
	}
	if w := do("POST", `{"far":true}`); w.Code != http.StatusBadRequest || !fake.ir.Near {
		t.Fatalf("POST without near = %d, groups %+v", w.Code, fake.ir)
	}
	if w := do("DELETE", ""); w.Code != http.StatusMethodNotAllowed {
		t.Fatalf("DELETE = %d", w.Code)
	}
	fake.ctrlErr = wyze.ErrNotSupported
	if w := do("GET", ""); w.Code != http.StatusNotImplemented {
		t.Fatalf("not supported = %d, want 501", w.Code)
	}
}

func TestHandleNightTrigger(t *testing.T) {
	fake := &fakeProducer{}
	seedStream(t, "nightcam", fake)
	do := func(method, body string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		handleNightTrigger(w, httptest.NewRequest(method, "/api/wyze/night_trigger?src=nightcam", strings.NewReader(body)))
		return w
	}
	for name, want := range map[string]byte{"dusk": 1, "dark": 2} {
		body := `{"trigger":"` + name + `"}`
		if w := do("POST", body); w.Code != http.StatusOK || fake.night != want {
			t.Fatalf("POST %s = %d, sent %d, want %d", name, w.Code, fake.night, want)
		}
		if w := do("GET", ""); strings.TrimSpace(w.Body.String()) != body {
			t.Fatalf("GET = %d %s, want %s", w.Code, w.Body, body)
		}
	}
	if w := do("POST", `{"trigger":"noon"}`); w.Code != http.StatusBadRequest {
		t.Fatalf("POST noon = %d", w.Code)
	}
	if w := do("DELETE", ""); w.Code != http.StatusMethodNotAllowed {
		t.Fatalf("DELETE = %d", w.Code)
	}
	fake.ctrlErr = wyze.ErrNotSupported
	if w := do("GET", ""); w.Code != http.StatusNotImplemented {
		t.Fatalf("not supported = %d, want 501", w.Code)
	}
}

func TestHandlePOSTTakePhoto(t *testing.T) {
	fake := &fakeProducer{}
	seedStream(t, "cam2", fake)

	req := httptest.NewRequest("POST", "/api/wyze/take_photo?src=cam2", nil)
	w := httptest.NewRecorder()
	handlePOSTTakePhoto(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d", w.Code, http.StatusOK)
	}
	if !fake.photo {
		t.Fatal("TakePhoto not called")
	}
}

func TestHandlePOSTSpotlight_CameraOffline(t *testing.T) {
	req := httptest.NewRequest("POST", "/api/wyze/spotlight?src=nope", strings.NewReader(`{"on":true}`))
	w := httptest.NewRecorder()
	handlePOSTSpotlight(w, req)

	if w.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want %d", w.Code, http.StatusNotFound)
	}
	// Body must mention src/camera so the bridge maps it to "camera offline".
	if body := w.Body.String(); !strings.Contains(body, "src") && !strings.Contains(body, "camera") {
		t.Fatalf("body = %q, want mention of src or camera", body)
	}
}

func TestHandlePOSTSpotlight_MethodNotAllowed(t *testing.T) {
	req := httptest.NewRequest("GET", "/api/wyze/spotlight?src=cam1", nil)
	w := httptest.NewRecorder()
	handlePOSTSpotlight(w, req)

	if w.Code != http.StatusMethodNotAllowed {
		t.Fatalf("status = %d, want %d", w.Code, http.StatusMethodNotAllowed)
	}
}

func TestHandlePOSTRotateAction_BodyKeys(t *testing.T) {
	for _, body := range []string{`{"direction":3,"speed":4}`, `{"dir":3,"speed":4}`} {
		fake := &fakeProducer{}
		seedStream(t, "camrot", fake)
		req := httptest.NewRequest("POST", "/api/wyze/rotate_action?src=camrot", strings.NewReader(body))
		w := httptest.NewRecorder()
		handlePOSTRotateAction(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("%s: status = %d, want %d", body, w.Code, http.StatusOK)
		}
		if fake.rotDir != 3 || fake.rotSpeed != 4 {
			t.Fatalf("%s: rotate = (%d, %d), want (3, 4)", body, fake.rotDir, fake.rotSpeed)
		}
		streams.Delete("camrot")
	}
}

func TestHandlePOSTPTZPosition_BodyKeys(t *testing.T) {
	for _, body := range []string{`{"v":20,"h":180}`, `{"vertical":20,"horizontal":180}`} {
		fake := &fakeProducer{}
		seedStream(t, "camptz", fake)
		req := httptest.NewRequest("POST", "/api/wyze/ptz_position?src=camptz", strings.NewReader(body))
		w := httptest.NewRecorder()
		handlePOSTPTZPosition(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("%s: status = %d, want %d", body, w.Code, http.StatusOK)
		}
		if fake.ptzV != 20 || fake.ptzH != 180 {
			t.Fatalf("%s: position = (%d, %d), want (20, 180)", body, fake.ptzV, fake.ptzH)
		}
		streams.Delete("camptz")
	}
}

func TestHandlePOSTPanToggles(t *testing.T) {
	tests := []struct {
		name    string
		handler http.HandlerFunc
		got     func(*fakeProducer) *bool
	}{
		{"pan_cruise", handlePOSTPanCruise, func(f *fakeProducer) *bool { return f.cruise }},
		{"motion_tracking", handlePOSTMotionTracking, func(f *fakeProducer) *bool { return f.tracking }},
	}
	for _, tt := range tests {
		for _, on := range []bool{true, false} {
			fake := &fakeProducer{}
			seedStream(t, "campan", fake)
			body, _ := json.Marshal(map[string]bool{"on": on})
			req := httptest.NewRequest("POST", "/api/wyze/"+tt.name+"?src=campan", strings.NewReader(string(body)))
			w := httptest.NewRecorder()
			tt.handler(w, req)
			if w.Code != http.StatusOK {
				t.Fatalf("%s %v: status = %d, want %d", tt.name, on, w.Code, http.StatusOK)
			}
			if got := tt.got(fake); got == nil || *got != on {
				t.Fatalf("%s: value = %v, want %v", tt.name, got, on)
			}
			streams.Delete("campan")
		}
	}
}

func TestHandleGETPTZState(t *testing.T) {
	seedStream(t, "camstate", &fakeProducer{})
	req := httptest.NewRequest("GET", "/api/wyze/ptz_state?src=camstate", nil)
	w := httptest.NewRecorder()
	handleGETPTZState(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d", w.Code, http.StatusOK)
	}
	var got struct {
		Vertical   int `json:"vertical"`
		Horizontal int `json:"horizontal"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatalf("body %q: %v", w.Body.String(), err)
	}
	if got.Vertical != 12 || got.Horizontal != 345 {
		t.Fatalf("state = %+v, want {Vertical:12 Horizontal:345}", got)
	}
}

func TestHandlePOSTSettingToggles(t *testing.T) {
	tests := []struct {
		name    string
		handler http.HandlerFunc
		got     func(*fakeProducer) *bool
	}{
		{"status_light", handlePOSTStatusLight, func(f *fakeProducer) *bool { return f.light }},
		{"motion_detection", handlePOSTMotionDetection, func(f *fakeProducer) *bool { return f.motion }},
		{"motion_tagging", handlePOSTMotionTagging, func(f *fakeProducer) *bool { return f.tagging }},
	}
	for _, tt := range tests {
		for _, on := range []bool{true, false} {
			fake := &fakeProducer{}
			seedStream(t, "camset", fake)
			body := fmt.Sprintf(`{"on":%v}`, on)
			req := httptest.NewRequest("POST", "/api/wyze/"+tt.name+"?src=camset", strings.NewReader(body))
			w := httptest.NewRecorder()
			tt.handler(w, req)
			if w.Code != http.StatusOK {
				t.Fatalf("%s %v: status = %d, want %d", tt.name, on, w.Code, http.StatusOK)
			}
			if got := tt.got(fake); got == nil || *got != on {
				t.Fatalf("%s: value = %v, want %v", tt.name, got, on)
			}
			streams.Delete("camset")
		}

		// A missing "on" key must not turn the setting off.
		fake := &fakeProducer{}
		seedStream(t, "camset", fake)
		req := httptest.NewRequest("POST", "/api/wyze/"+tt.name+"?src=camset", strings.NewReader(`{}`))
		w := httptest.NewRecorder()
		tt.handler(w, req)
		if w.Code != http.StatusBadRequest || tt.got(fake) != nil {
			t.Fatalf("%s {}: status = %d value = %v, want 400 and no call", tt.name, w.Code, tt.got(fake))
		}
		streams.Delete("camset")
	}
}

func TestHandlePOSTVideoValues(t *testing.T) {
	tests := []struct {
		name    string
		handler http.HandlerFunc
		body    string
		code    int
		want    int
		got     func(*fakeProducer) int
	}{
		{"bitrate", handlePOSTBitrate, `{"value":120}`, http.StatusOK, 120, func(f *fakeProducer) int { return f.bitrate }},
		{"bitrate", handlePOSTBitrate, `{"value":65535}`, http.StatusOK, 65535, func(f *fakeProducer) int { return f.bitrate }},
		{"bitrate", handlePOSTBitrate, `{"value":65536}`, http.StatusBadRequest, 0, func(f *fakeProducer) int { return f.bitrate }},
		{"bitrate", handlePOSTBitrate, `{"value":0}`, http.StatusBadRequest, 0, func(f *fakeProducer) int { return f.bitrate }},
		{"bitrate", handlePOSTBitrate, `{}`, http.StatusBadRequest, 0, func(f *fakeProducer) int { return f.bitrate }},
		{"fps", handlePOSTFPS, `{"value":20}`, http.StatusOK, 20, func(f *fakeProducer) int { return f.fps }},
		{"fps", handlePOSTFPS, `{"value":256}`, http.StatusBadRequest, 0, func(f *fakeProducer) int { return f.fps }},
	}
	for _, tt := range tests {
		fake := &fakeProducer{}
		seedStream(t, "camvid", fake)
		req := httptest.NewRequest("POST", "/api/wyze/"+tt.name+"?src=camvid", strings.NewReader(tt.body))
		w := httptest.NewRecorder()
		tt.handler(w, req)
		if w.Code != tt.code || tt.got(fake) != tt.want {
			t.Fatalf("%s %s: status = %d value = %d, want %d and %d", tt.name, tt.body, w.Code, tt.got(fake), tt.code, tt.want)
		}
		streams.Delete("camvid")
	}
}

func TestHandlePOSTBitrate_NotSupported(t *testing.T) {
	seedStream(t, "camdb", &fakeProducer{ctrlErr: fmt.Errorf("%w: bitrate on WYZEDB3", wyze.ErrNotSupported)})
	req := httptest.NewRequest("POST", "/api/wyze/bitrate?src=camdb", strings.NewReader(`{"value":120}`))
	w := httptest.NewRecorder()
	handlePOSTBitrate(w, req)
	if w.Code != http.StatusNotImplemented {
		t.Fatalf("status = %d, want %d", w.Code, http.StatusNotImplemented)
	}
}

func TestHandleGETParams(t *testing.T) {
	tests := []struct {
		query string
		code  int
		ids   []byte
	}{
		{"", http.StatusOK, wyze.DefaultParamIDs},
		{"&ids=1,21, 50", http.StatusOK, []byte{1, 21, 50}},
		{"&ids=1,0", http.StatusBadRequest, nil},
		{"&ids=1,256", http.StatusBadRequest, nil},
		{"&ids=x", http.StatusBadRequest, nil},
	}
	for _, tt := range tests {
		fake := &fakeProducer{}
		seedStream(t, "camparams", fake)
		req := httptest.NewRequest("GET", "/api/wyze/params?src=camparams"+strings.ReplaceAll(tt.query, " ", "%20"), nil)
		w := httptest.NewRecorder()
		handleGETParams(w, req)
		if w.Code != tt.code || !bytes.Equal(fake.paramIDs, tt.ids) {
			t.Fatalf("%q: status = %d ids = %v, want %d and %v", tt.query, w.Code, fake.paramIDs, tt.code, tt.ids)
		}
		if tt.code == http.StatusOK {
			var got map[string]int
			if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || got["1"] != 1 || got["5"] != 20 {
				t.Fatalf("%q: body = %q, err = %v", tt.query, w.Body.String(), err)
			}
		}
		streams.Delete("camparams")
	}
}

func TestHandleGETVideoParam(t *testing.T) {
	seedStream(t, "camvp", &fakeProducer{})
	req := httptest.NewRequest("GET", "/api/wyze/video_param?src=camvp", nil)
	w := httptest.NewRecorder()
	handleGETVideoParam(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d", w.Code, http.StatusOK)
	}
	var got wyze.VideoParam
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatalf("body %q: %v", w.Body.String(), err)
	}
	if got.Bitrate != 120 || got.FPS != 20 {
		t.Fatalf("video param = %+v, want bitrate 120 fps 20", got)
	}
}

// wakeProducer is a dialable fake: the stream gets it from a scheme handler,
// so it exists only while a consumer holds the stream.
type wakeProducer struct {
	*fakeProducer
	done     chan struct{}
	stopOnce sync.Once
}

func (p *wakeProducer) GetMedias() []*core.Media {
	return []*core.Media{{
		Kind:      core.KindVideo,
		Direction: core.DirectionRecvonly,
		Codecs:    []*core.Codec{{Name: core.CodecH264, ClockRate: 90000}},
	}}
}

func (p *wakeProducer) GetTrack(media *core.Media, codec *core.Codec) (*core.Receiver, error) {
	return core.NewReceiver(media, codec), nil
}

func (p *wakeProducer) Start() error {
	<-p.done
	return nil
}

func (p *wakeProducer) Stop() error {
	p.stopOnce.Do(func() { close(p.done) })
	return nil
}

func TestWakeControl(t *testing.T) {
	prev := wakeLinger
	wakeLinger = 0
	t.Cleanup(func() { wakeLinger = prev })

	prod := &wakeProducer{fakeProducer: &fakeProducer{}, done: make(chan struct{})}
	streams.HandleFunc("wyzewaketest", func(string) (core.Producer, error) { return prod, nil })
	if _, err := streams.New("camwake", "wyzewaketest://cam"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { streams.Delete("camwake") })

	h := withWake("POST", handlePOSTStatusLight)

	// No viewer and no wake: the camera is not dialed.
	req := httptest.NewRequest("POST", "/api/wyze/status_light?src=camwake", strings.NewReader(`{"on":true}`))
	w := httptest.NewRecorder()
	h(w, req)
	if w.Code != http.StatusNotFound {
		t.Fatalf("no wake: status = %d, want %d", w.Code, http.StatusNotFound)
	}

	req = httptest.NewRequest("POST", "/api/wyze/status_light?src=camwake&wake=1", strings.NewReader(`{"on":true}`))
	w = httptest.NewRecorder()
	h(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("wake: status = %d, want %d (%s)", w.Code, http.StatusOK, w.Body.String())
	}
	if prod.light == nil || !*prod.light {
		t.Fatalf("status light = %v, want true", prod.light)
	}

	select {
	case <-prod.done:
	case <-time.After(2 * time.Second):
		t.Fatal("woken producer not stopped after linger")
	}
}

func TestWakeMethodMismatch(t *testing.T) {
	h := withWake("POST", handlePOSTStatusLight)
	req := httptest.NewRequest("GET", "/api/wyze/status_light?src=nope&wake=1", nil)
	w := httptest.NewRecorder()
	h(w, req)
	if w.Code != http.StatusMethodNotAllowed {
		t.Fatalf("status = %d, want %d", w.Code, http.StatusMethodNotAllowed)
	}
}

// controlFake is a commands-only session that records Stop.
type controlFake struct {
	*fakeProducer
	stopped chan struct{}
}

func (c *controlFake) Stop() error { close(c.stopped); return nil }

func TestWakeControlSession(t *testing.T) {
	prevLinger, prevDial := wakeLinger, dialControl
	wakeLinger = 0
	t.Cleanup(func() { wakeLinger, dialControl = prevLinger, prevDial })

	streams.HandleFunc("wyze", func(string) (core.Producer, error) {
		return nil, fmt.Errorf("video must not be dialed")
	})
	if _, err := streams.New("camctl", "wyze://192.0.2.1?model=HL_BC"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { streams.Delete("camctl") })

	conn := &controlFake{fakeProducer: &fakeProducer{}, stopped: make(chan struct{})}
	var dialed []string
	dialControl = func(rawURL string) (controlConn, error) {
		dialed = append(dialed, rawURL)
		return conn, nil
	}

	h := withWake("POST", handlePOSTSpotlight)
	req := httptest.NewRequest("POST", "/api/wyze/spotlight?src=camctl&wake=control", strings.NewReader(`{"on":true}`))
	w := httptest.NewRecorder()
	h(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d (%s)", w.Code, http.StatusOK, w.Body.String())
	}
	if conn.spotlight == nil || !*conn.spotlight {
		t.Fatalf("spotlight = %v, want true", conn.spotlight)
	}
	if len(dialed) != 1 || dialed[0] != "wyze://192.0.2.1?model=HL_BC" {
		t.Fatalf("dialed = %v", dialed)
	}

	select {
	case <-conn.stopped:
	case <-time.After(2 * time.Second):
		t.Fatal("control session not stopped after linger")
	}
	if sessionController("camctl") != nil {
		t.Fatal("stopped session still listed")
	}
}

func TestWakeControlNoWyzeSource(t *testing.T) {
	streams.HandleFunc("wyzectltest", func(string) (core.Producer, error) { return nil, fmt.Errorf("no") })
	if _, err := streams.New("camnotutk", "wyzectltest://cam"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { streams.Delete("camnotutk") })

	h := withWake("POST", handlePOSTSpotlight)
	req := httptest.NewRequest("POST", "/api/wyze/spotlight?src=camnotutk&wake=control", strings.NewReader(`{"on":true}`))
	w := httptest.NewRecorder()
	h(w, req)
	if w.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want %d", w.Code, http.StatusNotFound)
	}
}

func TestHandleCruisePoints(t *testing.T) {
	fp := &fakeProducer{}
	seedStream(t, "camcruise", fp)

	w := httptest.NewRecorder()
	handleCruisePoints(w, httptest.NewRequest("GET", "/api/wyze/cruise_points?src=camcruise", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("GET status = %d", w.Code)
	}
	want := `{"points":[{"vertical":10,"horizontal":90,"time":10},{"vertical":20,"horizontal":270,"time":30}]}`
	if got := strings.TrimSpace(w.Body.String()); got != want {
		t.Fatalf("GET body = %s, want %s", got, want)
	}

	body := `{"points":[{"vertical":5,"horizontal":180,"time":15}]}`
	w = httptest.NewRecorder()
	handleCruisePoints(w, httptest.NewRequest("POST", "/api/wyze/cruise_points?src=camcruise", strings.NewReader(body)))
	if w.Code != http.StatusOK {
		t.Fatalf("POST status = %d body=%s", w.Code, w.Body.String())
	}
	if len(fp.points) != 1 || fp.points[0] != (wyze.CruisePoint{Vertical: 5, Horizontal: 180, Time: 15}) {
		t.Fatalf("points = %+v", fp.points)
	}

	w = httptest.NewRecorder()
	handleCruisePoints(w, httptest.NewRequest("PUT", "/api/wyze/cruise_points?src=camcruise", nil))
	if w.Code != http.StatusMethodNotAllowed || w.Header().Get("Allow") != "GET, POST" {
		t.Fatalf("PUT status = %d allow=%q", w.Code, w.Header().Get("Allow"))
	}
}
