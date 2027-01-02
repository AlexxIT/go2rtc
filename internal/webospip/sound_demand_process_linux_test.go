//go:build linux

package webospip

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// Exercise the actual exec.CommandContext/Wait path with a local stand-in
// for FFmpeg. The stand-in neither opens RTSP nor uses any physical device.
func TestSoundDemandReapsSubprocessAfterIdle(t *testing.T) {
	dir := t.TempDir()
	pidFile := filepath.Join(dir, "pid")
	script := "#!/bin/sh\nprintf '%s\\n' \"$$\" > \"$PIP_FAKE_PID\"\nexec /bin/sleep 120\n"
	if err := os.WriteFile(filepath.Join(dir, "ffmpeg"), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	t.Setenv("PIP_FAKE_PID", pidFile)
	monitor := NewSoundMonitor(-32, time.Second, "1")
	workerDone := make(chan struct{})
	demand := newSoundDemand(750*time.Millisecond, func(ctx context.Context) {
		defer close(workerDone)
		monitor.RunContext(ctx, "synthetic")
	})
	monitor.onDemand = demand.touch

	if _, err := os.Stat(pidFile); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("unexpected start without a request: %v", err)
	}

	monitor.Handler(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/", nil))
	deadline := time.Now().Add(650 * time.Millisecond)
	var pid int
	for time.Now().Before(deadline) {
		b, err := os.ReadFile(pidFile)
		if err == nil {
			pid, _ = strconv.Atoi(strings.TrimSpace(string(b)))
			if pid > 0 {
				break
			}
		} else if !errors.Is(err, os.ErrNotExist) {
			t.Fatal(err)
		}
		time.Sleep(5 * time.Millisecond)
	}
	if pid <= 0 {
		t.Fatal("no subprocess was observed while demand was active")
	}
	if err := syscall.Kill(pid, 0); err != nil {
		t.Fatalf("subprocess was not alive while demand was active: %v", err)
	}
	select {
	case <-workerDone:
	case <-time.After(4 * time.Second):
		t.Fatal("idle worker did not stop")
	}
	if err := syscall.Kill(pid, 0); !errors.Is(err, syscall.ESRCH) {
		t.Fatalf("idle subprocess was not reaped: %v", err)
	}
}
