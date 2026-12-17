package eseecloud

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestDialHTTPStatus(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
	}))
	defer s.Close()

	prod, err := Dial("eseecloud" + strings.TrimPrefix(s.URL, "http"))
	if prod != nil {
		_ = prod.Stop()
	}
	if err == nil || err.Error() != "403 Forbidden" {
		t.Fatalf("Dial error = %v, want 403 Forbidden", err)
	}
}
