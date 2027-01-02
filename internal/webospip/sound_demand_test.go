package webospip

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestSoundDemandLifecycle(t *testing.T) {
	started, stopped := make(chan struct{}, 4), make(chan struct{}, 4)
	d := newSoundDemand(100*time.Millisecond, func(ctx context.Context) {
		started <- struct{}{}
		<-ctx.Done()
		stopped <- struct{}{}
	})
	wait := func(ch chan struct{}) {
		t.Helper()
		select {
		case <-ch:
		case <-time.After(2 * time.Second):
			t.Fatal("worker timeout")
		}
	}
	m := NewSoundMonitor(-32, time.Second, "8554")
	m.onDemand = d.touch
	m.Handler(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/", nil))
	select {
	case <-started:
		t.Fatal("invalid request started worker")
	default:
	}
	m.Handler(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/", nil))
	wait(started)
	for i := 0; i < 5; i++ {
		d.touch()
	}
	select {
	case <-started:
		t.Fatal("duplicate worker")
	default:
	}
	wait(stopped)
	d.touch()
	wait(started)
	wait(stopped)
}

func TestSoundDemandRestartDuringCleanup(t *testing.T) {
	started := make(chan struct{}, 2)
	stopping := make(chan struct{}, 2)
	release := make(chan struct{})
	defer close(release)
	d := newSoundDemand(100*time.Millisecond, func(ctx context.Context) {
		started <- struct{}{}
		<-ctx.Done()
		stopping <- struct{}{}
		<-release
	})
	wait := func(ch chan struct{}) {
		t.Helper()
		select {
		case <-ch:
		case <-time.After(2 * time.Second):
			t.Fatal("worker timeout")
		}
	}
	d.touch()
	wait(started)
	wait(stopping)
	d.touch()
	select {
	case <-started:
		t.Fatal("overlapping workers during cleanup")
	default:
	}
	release <- struct{}{}
	wait(started)
	wait(stopping)
}

func TestSoundDemandClearsActivity(t *testing.T) {
	m := NewSoundMonitor(-32, time.Minute, "8554")
	stopped := make(chan struct{})
	d := newSoundDemand(50*time.Millisecond, func(ctx context.Context) {
		defer close(stopped)
		defer m.reset()
		m.observe(-10)
		<-ctx.Done()
	})
	d.touch()
	select {
	case <-stopped:
	case <-time.After(2 * time.Second):
		t.Fatal("worker did not stop")
	}
	if got := m.state(); got != "unavailable" {
		t.Fatalf("stale activity after shutdown: %s", got)
	}
	m.observe(-90)
	if got := m.state(); got != "quiet" {
		t.Fatalf("stale hold after restart: %s", got)
	}
}

// A monitor that exits independently must not mask a subsequent request until
// the full idle timeout. Existing audio sessions still serialize cleanup.
func TestSoundDemandRestartsAfterWorkerExit(t *testing.T) {
	started := make(chan struct{}, 2)
	d := newSoundDemand(30*time.Second, func(context.Context) { started <- struct{}{} })
	d.touch()
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("first worker did not start")
	}
	until := time.Now().Add(time.Second)
	for {
		d.mu.Lock()
		running := d.running
		d.mu.Unlock()
		if !running {
			break
		}
		if time.Now().After(until) {
			t.Fatal("exited worker still owns the demand slot")
		}
		time.Sleep(time.Millisecond)
	}
	d.touch()
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("second request did not restart a worker")
	}
}
