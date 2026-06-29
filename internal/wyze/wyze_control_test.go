package wyze

import (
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
}

func (f *fakeProducer) SetSpotlight(on bool) error              { f.spotlight = &on; return nil }
func (f *fakeProducer) SetIRLED(byte) error                     { return nil }
func (f *fakeProducer) SetNightVision(byte) error               { return nil }
func (f *fakeProducer) SetSiren(bool) error                     { return nil }
func (f *fakeProducer) SetHorizontalFlip(bool) error            { return nil }
func (f *fakeProducer) SetVerticalFlip(bool) error              { return nil }
func (f *fakeProducer) TakePhoto() error                        { f.photo = true; return nil }
func (f *fakeProducer) RotateByAction(byte, byte) error         { return nil }
func (f *fakeProducer) RotateByDegree(int16, int16, byte) error { return nil }
func (f *fakeProducer) SetPTZPosition(byte, uint16) error       { return nil }
func (f *fakeProducer) ResetRotation() error                    { return nil }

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
