package xiaomi

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestCenterMethod(t *testing.T) {
	w := httptest.NewRecorder()
	apiCenter(w, httptest.NewRequest(http.MethodGet, "/api/xiaomi/motor/center?src=test", nil))
	if w.Code != http.StatusMethodNotAllowed || w.Header().Get("Allow") != http.MethodPost {
		t.Fatalf("unexpected response: %d %v", w.Code, w.Header())
	}
}
