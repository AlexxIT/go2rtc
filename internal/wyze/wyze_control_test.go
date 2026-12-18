package wyze

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/AlexxIT/go2rtc/internal/streams"
	"github.com/AlexxIT/go2rtc/pkg/core"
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
	tracking  *bool
}

func (f *fakeProducer) SetSpotlight(on bool) error              { f.spotlight = &on; return nil }
func (f *fakeProducer) SetIRLED(byte) error                     { return nil }
func (f *fakeProducer) SetNightVision(byte) error               { return nil }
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
