package xiaomi

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestMotorQuery(t *testing.T) {
	for query, want := range map[string]int{
		"src=none&operation=1":         http.StatusNotFound,
		"src=none&operation=1&hold=30": http.StatusNotFound,
		"src=none&operation=5":         http.StatusBadRequest,
		"src=none&operation=1&hold=-1": http.StatusBadRequest,
		"src=none&operation=1&hold=1m": http.StatusBadRequest,
	} {
		w := httptest.NewRecorder()
		apiMotor(w, httptest.NewRequest("POST", "/api/xiaomi/motor?"+query, nil))
		if w.Code != want {
			t.Errorf("%s: status %d, want %d", query, w.Code, want)
		}
	}
}
