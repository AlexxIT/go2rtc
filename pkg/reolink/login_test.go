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
