package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/AlexxIT/go2rtc/internal/app"
)

func TestAPIHandlerParallel(t *testing.T) {
	app.SetInfo("version", "test")

	var wg sync.WaitGroup

	// Modules can add info while the API already serves requests
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := range 1000 {
			app.SetInfo("test", i)
		}
	}()

	for i := range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()

			host := fmt.Sprintf("host%d", i)
			for range 1000 {
				r := httptest.NewRequest("GET", "/api", nil)
				r.Host = host
				w := httptest.NewRecorder()
				apiHandler(w, r)

				var info map[string]any
				if err := json.Unmarshal(w.Body.Bytes(), &info); err != nil {
					t.Error(err)
					return
				}
				if info["host"] != host || info["version"] != "test" {
					t.Errorf("info = %v, want host %q and version test", info, host)
					return
				}
			}
		}()
	}
	wg.Wait()

	if _, ok := app.GetInfo()["host"]; ok {
		t.Error("shared info was changed by a request")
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
