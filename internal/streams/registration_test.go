package streams

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/AlexxIT/go2rtc/internal/app"
	"github.com/AlexxIT/go2rtc/pkg/core"
)

func TestPutPersistsBeforePublishing(t *testing.T) {
	HandleFunc("fixture", func(string) (core.Producer, error) { return nil, nil })
	originalPath := app.ConfigPath
	t.Cleanup(func() { app.ConfigPath = originalPath })
	dir := t.TempDir()
	const name = "test-put-persistence"
	t.Cleanup(func() { delete(streams, name) })

	put := func(source, condition string) int {
		t.Helper()
		query := url.Values{"name": {name}, "src": {source}}
		r := httptest.NewRequest(http.MethodPut, "/api/streams?"+query.Encode(), nil)
		r.Header.Set("If-None-Match", condition)
		w := httptest.NewRecorder()
		apiStreams(w, r)
		return w.Code
	}

	app.ConfigPath = filepath.Join(dir, "missing", "go2rtc.yaml")
	if status := put("fixture:first", "*"); status != http.StatusBadRequest || Get(name) != nil {
		t.Fatalf("failed persistence published a live stream, status=%d", status)
	}

	app.ConfigPath = filepath.Join(dir, "go2rtc.yaml")
	if status := put("fixture:first", "*"); status != http.StatusOK || Get(name) == nil {
		t.Fatalf("successful retry did not publish the stream, status=%d", status)
	}
	original := Get(name)
	if status := put("fixture:second", "*"); status != http.StatusPreconditionFailed || Get(name) != original {
		t.Fatalf("conditional PUT did not preserve the existing stream, status=%d", status)
	}
	if data, err := os.ReadFile(app.ConfigPath); err != nil || !strings.Contains(string(data), "fixture:first") ||
		strings.Contains(string(data), "fixture:second") {
		t.Fatalf("unexpected persisted configuration: %s (%v)", data, err)
	}
	if status := put("fixture:second", ""); status != http.StatusOK || Get(name) == original {
		t.Fatalf("ordinary PUT did not retain overwrite behavior, status=%d", status)
	}
}

func TestRegistrationValidationAndDeletion(t *testing.T) {
	HandleFunc("fixture", func(string) (core.Producer, error) { return nil, nil })
	HandleFunc("fixture-insecure", func(string) (core.Producer, error) { return nil, nil })
	MarkInsecure("fixture-insecure")

	for _, source := range []string{"fixture-unknown:source", "fixture-insecure:source", "fixture:has spaces"} {
		if stream, err := New("test-invalid", source); stream != nil || err == nil {
			t.Errorf("New accepted invalid source %q", source)
		}
	}

	originalPath := app.ConfigPath
	t.Cleanup(func() { app.ConfigPath = originalPath })
	dir := t.TempDir()
	app.ConfigPath = filepath.Join(dir, "go2rtc.yaml")
	const source = "fixture:registration"
	t.Cleanup(func() { Delete(source) })
	call := func(method, name string) *httptest.ResponseRecorder {
		t.Helper()
		query := url.Values{"src": {name}}
		w := httptest.NewRecorder()
		apiStreams(w, httptest.NewRequest(method, "/api/streams?"+query.Encode(), nil))
		return w
	}
	if status := call(http.MethodPut, "fixture-unknown:source").Code; status != http.StatusBadRequest {
		t.Fatalf("invalid PUT status = %d, want 400", status)
	}
	if status := call(http.MethodPut, source).Code; status != http.StatusOK || Get(source) == nil {
		t.Fatalf("PUT did not register the source under its default name, status = %d", status)
	}
	if w := call(http.MethodGet, source); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), source) {
		t.Fatalf("GET returned %d and %q", w.Code, w.Body.String())
	}
	app.ConfigPath = filepath.Join(dir, "missing", "go2rtc.yaml")
	if status := call(http.MethodDelete, source).Code; status != http.StatusBadRequest || Get(source) == nil {
		t.Fatalf("failed config write removed the stream, status = %d", status)
	}
	app.ConfigPath = filepath.Join(dir, "go2rtc.yaml")
	if status := call(http.MethodDelete, source).Code; status != http.StatusOK || Get(source) != nil {
		t.Fatalf("DELETE did not remove the stream, status = %d", status)
	}
}

func TestListWhileRegisteringStreams(t *testing.T) {
	HandleFunc("fixture", func(string) (core.Producer, error) { return nil, nil })
	originalPath := app.ConfigPath
	t.Cleanup(func() { app.ConfigPath = originalPath })
	app.ConfigPath = filepath.Join(t.TempDir(), "go2rtc.yaml")
	const count = 8
	for i := range count {
		name := fmt.Sprintf("test-concurrent-%d", i)
		t.Cleanup(func() { Delete(name) })
	}
	var wg sync.WaitGroup
	wg.Go(func() {
		for i := range count {
			query := url.Values{"name": {fmt.Sprintf("test-concurrent-%d", i)}, "src": {"fixture:source"}}
			w := httptest.NewRecorder()
			apiStreams(w, httptest.NewRequest(http.MethodPut, "/api/streams?"+query.Encode(), nil))
			if w.Code != http.StatusOK {
				t.Errorf("concurrent PUT returned %d", w.Code)
			}
		}
	})
	for range count {
		w := httptest.NewRecorder()
		apiStreams(w, httptest.NewRequest(http.MethodGet, "/api/streams", nil))
		if w.Code != http.StatusOK || !json.Valid(w.Body.Bytes()) {
			t.Error("stream listing did not return valid JSON")
		}
	}
	wg.Wait()
	for _, path := range []string{"/api/streams.dot", "/api/streams.dot?src=test-concurrent-0"} {
		w := httptest.NewRecorder()
		apiStreamsDOT(w, httptest.NewRequest(http.MethodGet, path, nil))
		if w.Code != http.StatusOK || !strings.HasPrefix(w.Body.String(), "digraph") {
			t.Errorf("graph for %q did not render", path)
		}
	}
}
