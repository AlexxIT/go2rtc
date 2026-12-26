package api

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestOptionsAuthWithAndWithoutCORS(t *testing.T) {
	protected := middlewareAuth("admin", "secret", true, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	for _, tt := range []struct {
		name    string
		handler http.Handler
		status  int
		origin  string
	}{
		{"wildcard", middlewareCORS(protected), http.StatusNoContent, "*"},
		{"disabled", protected, http.StatusUnauthorized, ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodOptions, "/api/streams", nil)
			req.Header.Set("Origin", "https://client.example")
			req.Header.Set("Access-Control-Request-Method", "GET")
			rec := httptest.NewRecorder()
			tt.handler.ServeHTTP(rec, req)
			if rec.Code != tt.status || rec.Header().Get("Access-Control-Allow-Origin") != tt.origin {
				t.Fatalf("status = %d, headers = %v", rec.Code, rec.Header())
			}
		})
	}
}

func TestMiddlewareAuth(t *testing.T) {
	ok := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {})

	tests := []struct {
		name       string
		remoteAddr string
		localAuth  bool
		user, pass string
		setAuth    bool
		status     int
	}{
		{"lan without auth", "192.168.1.10:5000", false, "", "", false, http.StatusUnauthorized},
		{"lan wrong password", "192.168.1.10:5000", false, "admin", "wrong", true, http.StatusUnauthorized},
		{"lan password prefix", "192.168.1.10:5000", false, "admin", "secre", true, http.StatusUnauthorized},
		{"lan wrong user", "192.168.1.10:5000", false, "root", "secret", true, http.StatusUnauthorized},
		{"lan valid", "192.168.1.10:5000", false, "admin", "secret", true, http.StatusOK},
		{"loopback skips auth", "127.0.0.1:5000", false, "", "", false, http.StatusOK},
		{"loopback with local_auth", "127.0.0.1:5000", true, "", "", false, http.StatusUnauthorized},
		{"loopback with local_auth valid", "127.0.0.1:5000", true, "admin", "secret", true, http.StatusOK},
	}

	handler := middlewareAuth("admin", "secret", false, ok)
	handlerLocal := middlewareAuth("admin", "secret", true, ok)

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := httptest.NewRequest("GET", "/api/streams", nil)
			r.RemoteAddr = tt.remoteAddr
			if tt.setAuth {
				r.SetBasicAuth(tt.user, tt.pass)
			}
			w := httptest.NewRecorder()
			if tt.localAuth {
				handlerLocal.ServeHTTP(w, r)
			} else {
				handler.ServeHTTP(w, r)
			}
			if w.Code != tt.status {
				t.Fatalf("status = %d, want %d", w.Code, tt.status)
			}
		})
	}
}
