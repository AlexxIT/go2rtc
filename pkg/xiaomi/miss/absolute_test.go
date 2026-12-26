package miss

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"testing"
)

func TestNativePTZModels(t *testing.T) {
	for _, tc := range []struct {
		model, subdid string
		want          bool
	}{
		{"xiaomi.camera.c01a01", "", true},
		{"xiaomi.camera.c01a01", "child", false},
		{"chuangmi.camera.046c04", "", false},
		{"", "", false},
	} {
		c := &Client{model: tc.model, subdid: tc.subdid}
		if c.nativePTZ() != tc.want {
			t.Errorf("unexpected support for %q subdid %q", tc.model, tc.subdid)
		}
	}
}

func TestC300Absolute(t *testing.T) {
	for _, tc := range []struct {
		name    string
		samples [][2]int
		writes  int
		wantErr bool
	}{
		{"centered", [][2]int{{47, 55}}, 0, false},
		{"recorded start and finish", [][2]int{{45, 37}, {49, 49}, {49, 49}}, 1, false},
		{"still moving", [][2]int{{45, 37}, {46, 40}, {49, 49}, {49, 49}}, 1, false},
		{"late reply", [][2]int{{45, 37}, {49, 49}, {45, 37}, {45, 37}}, 1, true},
		{"stalled", [][2]int{{10, 10}, {10, 10}, {10, 10}, {10, 10}}, 1, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reads, writes := 0, 0
			position := func() (int, int, error) {
				if tc.wantErr && reads >= len(tc.samples) {
					reads++
					p := tc.samples[len(tc.samples)-1]
					return p[0], p[1], nil
				}
				if reads >= len(tc.samples) {
					t.Fatal("unexpected position request")
				}
				p := tc.samples[reads]
				reads++
				return p[0], p[1], nil
			}
			write := func(data []byte) error {
				writes++
				if len(data) < 4 || binary.BigEndian.Uint32(data) != 0x112 ||
					string(data[4:]) != `{"operation":13,"angle":50,"elevation":50}` {
					t.Fatalf("unexpected command %x", data)
				}
				return nil
			}
			err := verifyAbsolute(t.Context(), 50, 50, true, position, write, 0)
			wantReads := len(tc.samples)
			if tc.wantErr {
				wantReads = 9 // initial position plus eight polls
			}
			if (err != nil) != tc.wantErr || writes != tc.writes || reads != wantReads {
				t.Fatalf("err=%v writes=%d reads=%d", err, writes, reads)
			}
		})
	}
}

func TestC300CancelAfterRead(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	err := verifyAbsolute(ctx, 50, 50, true, func() (int, int, error) {
		cancel()
		return 10, 10, nil
	}, func([]byte) error {
		t.Fatal("motion after cancellation")
		return nil
	}, 0)
	if !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestC300WriteError(t *testing.T) {
	want := errors.New("connection closed")
	err := verifyAbsolute(t.Context(), 50, 50, false, func() (int, int, error) {
		return 47, 49, nil
	}, func([]byte) error { return want }, 0)
	if !errors.Is(err, want) {
		t.Fatalf("write error: %v", err)
	}
}

func TestC300DelayedPanConfirmation(t *testing.T) {
	// Synthetic sequence based on the 60/50 hardware test. The first
	// two intermediate samples were not captured in the original run.
	samples := [][2]int{
		{49, 48}, {49, 48}, {49, 48}, {70, 77}, {59, 77},
		{59, 48}, {59, 48},
	}
	reads, writes := 0, 0
	err := verifyAbsolute(t.Context(), 60, 50, false, func() (int, int, error) {
		if reads >= len(samples) {
			t.Fatal("unexpected position request")
		}
		p := samples[reads]
		reads++
		return p[0], p[1], nil
	}, func(data []byte) error {
		writes++
		if string(data) != string(absoluteCommand(60, 50)) {
			t.Fatal("unexpected motor command")
		}
		return nil
	}, 0)
	if err != nil || writes != 1 || reads != len(samples) {
		t.Fatalf("err=%v writes=%d reads=%d", err, writes, reads)
	}
}

func TestC300AbsoluteWithinTolerance(t *testing.T) {
	for _, tc := range []struct {
		name      string
		a, e      int
		angle, el int
	}{
		{"exact", 60, 50, 60, 50},
		{"repeated target", 59, 48, 60, 50},
		{"lower boundary", 58, 48, 60, 50},
		{"upper boundary", 62, 52, 60, 50},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reads := 0
			err := verifyAbsolute(t.Context(), tc.angle, tc.el, false, func() (int, int, error) {
				reads++
				return tc.a, tc.e, nil
			}, func([]byte) error {
				t.Fatal("movement requested while already within tolerance")
				return nil
			}, 0)
			if err != nil || reads != 1 {
				t.Fatalf("err=%v reads=%d, want nil and one read", err, reads)
			}
		})
	}
}

func TestC300AbsoluteOutsideTolerance(t *testing.T) {
	for _, start := range [][2]int{{57, 48}, {63, 52}, {59, 47}, {61, 53}} {
		t.Run(fmt.Sprintf("%d_%d", start[0], start[1]), func(t *testing.T) {
			samples := [][2]int{start, {59, 48}, {59, 48}}
			reads, writes := 0, 0
			err := verifyAbsolute(t.Context(), 60, 50, false, func() (int, int, error) {
				if reads >= len(samples) {
					t.Fatal("unexpected position request")
				}
				p := samples[reads]
				reads++
				return p[0], p[1], nil
			}, func(data []byte) error {
				writes++
				if string(data) != string(absoluteCommand(60, 50)) {
					t.Fatal("unexpected motor command")
				}
				return nil
			}, 0)
			if err != nil || reads != len(samples) || writes != 1 {
				t.Fatalf("err=%v reads=%d writes=%d", err, reads, writes)
			}
		})
	}
}
