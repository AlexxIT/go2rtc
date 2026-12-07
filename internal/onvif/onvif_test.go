package onvif

import (
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/AlexxIT/go2rtc/internal/rtsp"
	"github.com/AlexxIT/go2rtc/pkg/onvif"
)

func TestMediaURIEscapesStreamName(t *testing.T) {
	prev := rtsp.Port
	rtsp.Port = "8554"
	t.Cleanup(func() { rtsp.Port = prev })

	request := func(operation, token string) string {
		body := `<s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body>` +
			`<trt:` + operation + ` xmlns:trt="http://www.onvif.org/ver10/media/wsdl">` +
			`<trt:ProfileToken>` + token + `</trt:ProfileToken></trt:` + operation + `></s:Body></s:Envelope>`
		r := httptest.NewRequest("POST", "/onvif/device_service", strings.NewReader(body))
		r.Host = "192.168.1.10:1984"
		w := httptest.NewRecorder()
		onvifDeviceService(w, r)
		return onvif.FindTagValue(w.Body.Bytes(), "Uri")
	}

	// Home Assistant names streams like camera_<percent-encoded unique id>
	for _, tt := range []struct {
		operation string
		name      string
		want      string
	}{
		{onvif.MediaGetStreamUri, "camera_FD%3A53", "rtsp://192.168.1.10:8554/camera_FD%253A53"},
		{onvif.MediaGetSnapshotUri, "camera_FD%3A53", "http://192.168.1.10:1984/api/frame.jpeg?src=camera_FD%253A53"},
		{onvif.MediaGetStreamUri, "camera1", "rtsp://192.168.1.10:8554/camera1"},
		{onvif.MediaGetSnapshotUri, "camera1", "http://192.168.1.10:1984/api/frame.jpeg?src=camera1"},
	} {
		if got := request(tt.operation, tt.name); got != tt.want {
			t.Errorf("%s(%q) = %q, want %q", tt.operation, tt.name, got, tt.want)
		}
	}
}
