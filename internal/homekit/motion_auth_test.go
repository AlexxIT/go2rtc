package homekit

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestMotionAPIRequiresPerCameraToken(t *testing.T) {
	previous := motionTokens
	motionTokens = map[string]string{"front": "front-token", "rear": "rear-token"}
	t.Cleanup(func() { motionTokens = previous })
	for _, c := range []struct {
		id, token string
		status    int
	}{
		{"front", "", http.StatusUnauthorized},
		{"front", "rear-token", http.StatusUnauthorized},
		{"unknown", "front-token", http.StatusUnauthorized},
		{"front", "front-token", http.StatusNotFound},
	} {
		req := httptest.NewRequest(http.MethodPost, "/api/homekit/motion?id="+c.id, nil)
		req.Header.Set("X-Go2rtc-Motion-Token", c.token)
		res := httptest.NewRecorder()
		apiMotion(res, req)
		if res.Code != c.status {
			t.Fatalf("%s: got %d, want %d", c.id, res.Code, c.status)
		}
	}
}
