package wyze

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/AlexxIT/go2rtc/internal/streams"
	"github.com/AlexxIT/go2rtc/pkg/wyze"
)

func (f *fakeProducer) note(name string, v any) error {
	if f.picture == nil {
		f.picture = map[string]any{}
	}
	f.picture[name] = v
	return f.ctrlErr
}

func (f *fakeProducer) SetTimeWatermark(on bool) error     { return f.note("time_watermark", on) }
func (f *fakeProducer) SetLogoWatermark(on bool) error     { return f.note("logo_watermark", on) }
func (f *fakeProducer) SetRecordSound(on bool) error       { return f.note("record_sound", on) }
func (f *fakeProducer) SetSoundDetection(on bool) error    { return f.note("sound_detection", on) }
func (f *fakeProducer) SetMotionSensitivity(v int) error   { return f.note("motion_sensitivity", v) }
func (f *fakeProducer) SetSoundSensitivity(v int) error    { return f.note("sound_sensitivity", v) }
func (f *fakeProducer) SetLight(info wyze.LightInfo) error { return f.note("light", *info.Brightness) }
func (f *fakeProducer) GetLight() (*wyze.LightInfo, error) {
	on, v := true, 60
	return &wyze.LightInfo{On: &on, Brightness: &v}, f.ctrlErr
}

func TestPictureEndpoints(t *testing.T) {
	bodies := map[string]struct {
		body string
		want any
		bad  string
	}{
		"time_watermark":     {`{"on":true}`, true, `{}`},
		"logo_watermark":     {`{"on":false}`, false, `{}`},
		"record_sound":       {`{"on":true}`, true, `{}`},
		"sound_detection":    {`{"on":false}`, false, `{}`},
		"motion_sensitivity": {`{"value":100}`, 100, `{"value":101}`},
		"sound_sensitivity":  {`{"value":1}`, 1, `{"value":0}`},
		"light":              {`{"brightness":30}`, 30, `{"brightness":0}`},
	}
	for _, spec := range pictureEndpoints {
		tt, ok := bodies[spec.name]
		if !ok {
			t.Errorf("%s has no test", spec.name)
			continue
		}
		fake := &fakeProducer{}
		seedStream(t, "campic", fake)
		post := func(body string) int {
			w := httptest.NewRecorder()
			spec.handler(w, httptest.NewRequest("POST", "/api/wyze/"+spec.name+"?src=campic", strings.NewReader(body)))
			return w.Code
		}
		if code := post(tt.bad); code != http.StatusBadRequest || fake.picture != nil {
			t.Errorf("%s %s: status %d, sent %v", spec.name, tt.bad, code, fake.picture)
		}
		if code := post(tt.body); code != http.StatusOK || fake.picture[spec.name] != tt.want {
			t.Errorf("%s: status %d, sent %v, want %v", spec.name, code, fake.picture, tt.want)
		}
		fake.ctrlErr = wyze.ErrNotSupported
		if code := post(tt.body); code != http.StatusNotImplemented {
			t.Errorf("%s not supported: status %d, want 501", spec.name, code)
		}
		streams.Delete("campic")
	}
}

func TestGetLight(t *testing.T) {
	seedStream(t, "camlight", &fakeProducer{})
	w := httptest.NewRecorder()
	handleLight(w, httptest.NewRequest("GET", "/api/wyze/light?src=camlight", nil))
	if got := strings.TrimSpace(w.Body.String()); w.Code != http.StatusOK || got != `{"on":true,"brightness":60}` {
		t.Errorf("status %d body %s", w.Code, got)
	}
}
