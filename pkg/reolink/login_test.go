package reolink

import (
	"context"
	"errors"
	"net"
	"testing"
	"testing/synctest"
	"time"

	"github.com/AlexxIT/go2rtc/pkg/baichuan"
)

func TestRefetchDialTimeoutArmsCooldown(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := testRegistry(nil)
		c := &Camera{registry: r}
		p := Producer{camera: c, source: &source{}, ctx: t.Context(), stopCtx: t.Context(),
			state: profileActive, history: new(refetchHistory)}
		p.open = func(ctx context.Context, _ *Camera, _ source) (profileInput, error) {
			<-ctx.Done()
			err := &net.OpError{Op: "dial", Err: ctx.Err()}
			if !dialFailure(ctx, err) {
				t.Error("refetch's own dial timeout skipped cooldown")
			}
			return nil, err
		}
		p.refetch(newScriptedProfileInput(1), context.DeadlineExceeded)
	})
}

func TestLoginCooldownAdmitsOneRetry(t *testing.T) {
	now := time.Unix(0, 0)
	registry := testRegistry(nil)
	key := cameraKey{endpoint: "camera:9000"}
	registry.finishLogin(key, nil, &baichuan.StatusError{Command: 1, Code: loginRefusedStatus}, now)
	if _, err := registry.beginLogin(key, now); !errors.Is(err, errLoginCooldown) {
		t.Fatalf("camera rejection did not block another login: %v", err)
	}
	now = now.Add(initialLoginCooldown)
	retry, err := registry.beginLogin(key, now)
	if err != nil || retry == nil {
		t.Fatalf("cooldown never admitted a retry: %v", err)
	}
	registry.finishLogin(key, retry, context.DeadlineExceeded, now)
	if retry, err := registry.beginLogin(key, now); err != nil || retry == nil {
		t.Fatalf("network timeout extended the credential cooldown: %v", err)
	}
}

func TestTCPDialCooldownCeiling(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		registry := testRegistry(nil)
		const endpoint = "camera:9000"
		// The malformed address fails TCP dial before opening a socket.
		cfg := baichuan.NewConfig("[::1", "", "")
		start := time.Now()
		for _, step := range []struct {
			elapsed time.Duration
			delay   time.Duration
		}{
			{0, time.Second},
			{179 * time.Second, time.Second},
			{180 * time.Second, 2 * time.Second},
			{182 * time.Second, 4 * time.Second},
			{186 * time.Second, 8 * time.Second},
			{194 * time.Second, 15 * time.Second},
			{209 * time.Second, 15 * time.Second},
			{240 * time.Second, 15 * time.Second},
			{555 * time.Second, time.Second},
		} {
			time.Sleep(time.Until(start.Add(step.elapsed)))
			if _, err := registry.dialCamera(t.Context(), endpoint, cfg); !dialFailure(t.Context(), err) {
				t.Fatalf("at %v, wanted TCP dial failure, got %v", step.elapsed, err)
			}
			if got := registry.dials[endpoint].until.Sub(time.Now()); got != step.delay {
				t.Fatalf("at %v, cooldown = %v, want %v", step.elapsed, got, step.delay)
			}
			if _, err := registry.dialCamera(t.Context(), endpoint, cfg); !errors.Is(err, errDialCooldown) {
				t.Fatalf("at %v, TCP cooldown did not block retry: %v", step.elapsed, err)
			}
		}
	})
}

func TestLoginCooldownCeiling(t *testing.T) {
	registry := testRegistry(nil)
	key := cameraKey{endpoint: "camera:9000"}
	rejected := &baichuan.StatusError{Command: 1, Code: loginRefusedStatus}
	now := time.Unix(0, 0)
	for _, seconds := range []time.Duration{15, 30, 60, 120, 240, 300, 300} {
		trial, err := registry.beginLogin(key, now)
		if err != nil {
			t.Fatalf("login retry after cooldown: %v", err)
		}
		registry.finishLogin(key, trial, rejected, now)
		want := seconds * time.Second
		if got := registry.logins[key].until.Sub(now); got != want {
			t.Fatalf("login cooldown = %v, want %v", got, want)
		}
		now = now.Add(want)
	}
}
