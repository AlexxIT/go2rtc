package wyze

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	pkgwyze "github.com/AlexxIT/go2rtc/pkg/wyze"
)

type fakePTZController struct {
	position pkgwyze.PTZPosition
	err      error
	h, v     int16
	speed    uint8
}

func (f *fakePTZController) Position() (pkgwyze.PTZPosition, error) {
	return f.position, f.err
}

func (f *fakePTZController) PTZRelative(horizontal, vertical int16, speed uint8) error {
	f.h, f.v, f.speed = horizontal, vertical, speed
	return f.err
}

func lookupController(controller ptzController, err error) ptzLookup {
	return func(string) (ptzController, error) { return controller, err }
}

func TestPositionAPI(t *testing.T) {
	controller := &fakePTZController{position: pkgwyze.PTZPosition{RawField: 0xFFF60000, X: -50, Y: 42}}
	req := httptest.NewRequest(http.MethodGet, "/api/wyze/position?src=cam", nil)
	w := httptest.NewRecorder()
	handlePosition(w, req, lookupController(controller, nil))
	var response struct {
		RawField uint32 `json:"raw_field"`
		X        int16  `json:"x"`
		Y        uint8  `json:"y"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	if w.Code != http.StatusOK || response.RawField != 0xFFF60000 || response.X != -50 || response.Y != 42 {
		t.Fatalf("response: %d %s", w.Code, w.Body.String())
	}
}

func TestPositionAPIValidation(t *testing.T) {
	tests := []struct {
		method string
		url    string
		lookup ptzLookup
		code   int
	}{
		{http.MethodPost, "/api/wyze/position?src=cam", lookupController(nil, nil), http.StatusMethodNotAllowed},
		{http.MethodGet, "/api/wyze/position", lookupController(nil, nil), http.StatusBadRequest},
		{http.MethodGet, "/api/wyze/position?src=cam", lookupController(nil, errPTZStreamInactive), http.StatusConflict},
		{http.MethodGet, "/api/wyze/position?src=cam", lookupController(&fakePTZController{err: errors.New("read failed")}, nil), http.StatusBadGateway},
	}
	for _, tt := range tests {
		w := httptest.NewRecorder()
		handlePosition(w, httptest.NewRequest(tt.method, tt.url, nil), tt.lookup)
		if w.Code != tt.code {
			t.Fatalf("%s %s: got %d, want %d", tt.method, tt.url, w.Code, tt.code)
		}
	}
}

func TestPTZAPI(t *testing.T) {
	controller := new(fakePTZController)
	req := httptest.NewRequest(http.MethodPost, "/api/wyze/ptz?src=cam&horizontal=-50&vertical=30&speed=10", nil)
	w := httptest.NewRecorder()
	handlePTZ(w, req, lookupController(controller, nil))
	if w.Code != http.StatusOK || controller.h != -50 || controller.v != 30 || controller.speed != 10 {
		t.Fatalf("response=%d %s movement=%d,%d,%d", w.Code, w.Body.String(), controller.h, controller.v, controller.speed)
	}
}

func TestPTZAPIValidation(t *testing.T) {
	tests := []struct {
		method string
		query  string
		lookup ptzLookup
		code   int
	}{
		{http.MethodGet, "src=cam&horizontal=1&vertical=0&speed=1", lookupController(nil, nil), http.StatusMethodNotAllowed},
		{http.MethodPost, "horizontal=1&vertical=0&speed=1", lookupController(nil, nil), http.StatusBadRequest},
		{http.MethodPost, "src=cam&horizontal=0&vertical=0&speed=1", lookupController(nil, nil), http.StatusBadRequest},
		{http.MethodPost, "src=cam&horizontal=51&vertical=0&speed=1", lookupController(nil, nil), http.StatusBadRequest},
		{http.MethodPost, "src=cam&horizontal=0&vertical=-31&speed=1", lookupController(nil, nil), http.StatusBadRequest},
		{http.MethodPost, "src=cam&horizontal=1&vertical=0&speed=0", lookupController(nil, nil), http.StatusBadRequest},
		{http.MethodPost, "src=cam&horizontal=1&vertical=0&speed=11", lookupController(nil, nil), http.StatusBadRequest},
		{http.MethodPost, "src=cam&horizontal=left&vertical=0&speed=1", lookupController(nil, nil), http.StatusBadRequest},
		{http.MethodPost, "src=cam&horizontal=1&vertical=0&speed=1", lookupController(nil, errPTZStreamInactive), http.StatusConflict},
		{http.MethodPost, "src=cam&horizontal=1&vertical=0&speed=1", lookupController(&fakePTZController{err: errors.New("write failed")}, nil), http.StatusBadGateway},
	}
	for _, tt := range tests {
		w := httptest.NewRecorder()
		req := httptest.NewRequest(tt.method, "/api/wyze/ptz?"+tt.query, nil)
		handlePTZ(w, req, tt.lookup)
		if w.Code != tt.code {
			t.Fatalf("%s %s: got %d, want %d", tt.method, tt.query, w.Code, tt.code)
		}
	}
}
