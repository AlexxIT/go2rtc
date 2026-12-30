package api

import (
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/AlexxIT/go2rtc/internal/app"
)

func TestInitDefersListenUntilStart(t *testing.T) {
	// Pick an unused loopback port, then release it for api.Start.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	addr := ln.Addr().String()
	wantPort := ln.Addr().(*net.TCPAddr).Port
	if err := ln.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}

	oldHandler := Handler
	oldPort := Port
	oldBasePath := basePath
	oldAllowPaths := allowPaths
	oldPending := pendingListeners
	oldMux := http.DefaultServeMux
	t.Cleanup(func() {
		Handler = oldHandler
		Port = oldPort
		basePath = oldBasePath
		allowPaths = oldAllowPaths
		pendingListeners = oldPending
		http.DefaultServeMux = oldMux
	})

	http.DefaultServeMux = http.NewServeMux()
	dir := t.TempDir()
	cfg := fmt.Sprintf("api:\n  listen: %s\n", addr)
	if err := os.WriteFile(filepath.Join(dir, "go2rtc.yaml"), []byte(cfg), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	t.Chdir(dir)
	app.Init()

	Init()
	if Port != wantPort {
		t.Fatalf("Port = %d, want %d", Port, wantPort)
	}

	// Before Start, nothing should be accepting connections.
	conn, err := net.DialTimeout("tcp", addr, 100*time.Millisecond)
	if err == nil {
		_ = conn.Close()
		t.Fatalf("expected %s not to listen before Start()", addr)
	}

	// Register a route after Init and before Start (like streams/mjpeg modules do).
	const route = "/api/test-deferred-listen"
	HandleFunc(route, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})

	Start()
	// Calling Start a second time must be a no-op (no double bind/panic).
	Start()

	client := &http.Client{Timeout: 500 * time.Millisecond}
	var resp *http.Response
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		resp, err = client.Get("http://" + addr + route)
		if err == nil {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err != nil {
		t.Fatalf("GET %s failed: %v", route, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET %s status = %d, want %d", route, resp.StatusCode, http.StatusOK)
	}
}
