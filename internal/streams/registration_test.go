package streams

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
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
