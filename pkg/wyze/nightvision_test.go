package wyze

import (
	"encoding/binary"
	"testing"

	"github.com/AlexxIT/go2rtc/pkg/tutk"
)

func TestNightVisionSetRequest(t *testing.T) {
	for _, mode := range []byte{NightVisionOn, NightVisionOff, NightVisionAuto} {
		b, err := nightVisionSetRequest(mode)
		if err != nil {
			t.Fatalf("mode %d: %v", mode, err)
		}
		if len(b) != 17 || string(b[:2]) != "HL" || b[2] != 5 {
			t.Fatalf("mode %d: bad header % x", mode, b)
		}
		if got := binary.LittleEndian.Uint16(b[4:]); got != KCmdSetNightVision {
			t.Fatalf("cmd = %d, want %d", got, KCmdSetNightVision)
		}
		if got := binary.LittleEndian.Uint16(b[6:]); got != 1 {
			t.Fatalf("len = %d, want 1", got)
		}
		if b[16] != mode {
			t.Fatalf("payload = %d, want %d", b[16], mode)
		}
	}
}

func TestNightVisionSetRequestRejectsOtherValues(t *testing.T) {
	// The app maps UNKNOWN to 3 (auto); we refuse anything that is not 1, 2 or 3.
	for _, mode := range []byte{0, 4, 5, 255} {
		if _, err := nightVisionSetRequest(mode); err == nil {
			t.Fatalf("mode %d accepted", mode)
		}
	}
}

func TestParseNightVisionSetReply(t *testing.T) {
	cases := []struct {
		name    string
		reply   []byte
		want    bool
		wantErr bool
	}{
		{"accepted", tutk.HL(KCmdSetNightVisionResp, []byte{1}), true, false},
		{"refused", tutk.HL(KCmdSetNightVisionResp, []byte{0}), false, false},
		{"empty payload", tutk.HL(KCmdSetNightVisionResp, nil), false, true},
		{"wrong command", tutk.HL(KCmdGetNightVisionResp, []byte{1}), false, true},
		{"not HL", []byte("garbage-garbage-garbage"), false, true},
	}
	for _, tc := range cases {
		got, err := parseNightVisionSetReply(tc.reply)
		if (err != nil) != tc.wantErr || got != tc.want {
			t.Errorf("%s: got (%v, %v), want (%v, err=%v)", tc.name, got, err, tc.want, tc.wantErr)
		}
	}
}
