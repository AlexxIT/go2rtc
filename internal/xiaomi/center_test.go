package xiaomi

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestCenterMethod(t *testing.T) {
	w := httptest.NewRecorder()
	apiCenter(w, httptest.NewRequest(http.MethodGet, "/api/xiaomi/motor/center?src=test", nil))
	if w.Code != http.StatusMethodNotAllowed || w.Header().Get("Allow") != http.MethodPost {
		t.Fatalf("unexpected response: %d %v", w.Code, w.Header())
	}
}

type centerTestMotor struct {
	moves            int
	angle, elevation int
	moveErr          error
}

func (*centerTestMotor) Motor(int) error { return nil }

func (*centerTestMotor) Position() (int, int, error) { return 50, 50, nil }

func (m *centerTestMotor) MoveTo(a, e int) error {
	m.moves++
	m.angle, m.elevation = a, e
	return m.moveErr
}

type centerTestNative struct {
	centerTestMotor
	supported bool
	calls     int
	centerErr error
}

func (m *centerTestNative) SupportsCenter() bool { return m.supported }

func (m *centerTestNative) Center(context.Context) error {
	m.calls++
	return m.centerErr
}

type centerTestUnsupported struct{}

func (centerTestUnsupported) Motor(int) error { return nil }

func TestCenterNative(t *testing.T) {
	m := &centerTestNative{supported: true}
	if err := centerMotor(t.Context(), m); err != nil || m.calls != 1 || m.moves != 0 {
		t.Fatalf("err=%v native=%d steps=%d", err, m.calls, m.moves)
	}
}

func TestCenterNativeErrorDoesNotFallback(t *testing.T) {
	want := errors.New("native move not confirmed")
	m := &centerTestNative{supported: true, centerErr: want}
	if err := centerMotor(t.Context(), m); !errors.Is(err, want) || m.calls != 1 || m.moves != 0 {
		t.Fatalf("err=%v native=%d steps=%d", err, m.calls, m.moves)
	}
}

func TestCenterStepFallback(t *testing.T) {
	t.Run("step-only producer", func(t *testing.T) {
		m := &centerTestMotor{}
		if err := centerMotor(t.Context(), m); err != nil || m.moves != 1 || m.angle != 50 || m.elevation != 50 {
			t.Fatalf("err=%v steps=%d target=%d/%d", err, m.moves, m.angle, m.elevation)
		}
	})
	t.Run("native capability false", func(t *testing.T) {
		m := &centerTestNative{supported: false}
		if err := centerMotor(t.Context(), m); err != nil || m.calls != 0 || m.moves != 1 || m.angle != 50 || m.elevation != 50 {
			t.Fatalf("err=%v native=%d steps=%d target=%d/%d", err, m.calls, m.moves, m.angle, m.elevation)
		}
	})
}

func TestCenterStepError(t *testing.T) {
	want := errors.New("step move failed")
	m := &centerTestMotor{moveErr: want}
	if err := centerMotor(t.Context(), m); !errors.Is(err, want) || m.moves != 1 {
		t.Fatalf("err=%v steps=%d", err, m.moves)
	}
}

func TestCenterUnsupportedMotor(t *testing.T) {
	if err := centerMotor(t.Context(), centerTestUnsupported{}); !errors.Is(err, errCenterUnsupported) {
		t.Fatalf("err=%v", err)
	}
}

func TestCenterCanceled(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	m := &centerTestNative{supported: true}
	if err := centerMotor(ctx, m); !errors.Is(err, context.Canceled) || m.calls != 0 || m.moves != 0 {
		t.Fatalf("err=%v native=%d steps=%d", err, m.calls, m.moves)
	}
}

func TestCenterMissingStream(t *testing.T) {
	w := httptest.NewRecorder()
	apiCenter(w, httptest.NewRequest(http.MethodPost, "/api/xiaomi/motor/center?src=nonexistent", nil))
	if w.Code != http.StatusNotFound {
		t.Fatalf("unexpected response: %d", w.Code)
	}
}
