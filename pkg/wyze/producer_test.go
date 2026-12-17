package wyze

import (
	"bytes"
	"encoding/base64"
	"testing"

	"github.com/AlexxIT/go2rtc/pkg/h264"
)

func TestIsSD(t *testing.T) {
	// Wyze Cam v3 (WYZE_CAKP2JFUS) asked for HD: the first SPS is still the 640x360 one
	sd, _ := base64.StdEncoding.DecodeString("J00AMudAUBf8s1AQEB8AAAMAAQAAAwAoMTADqYAFfl//wKA=")
	hd, _ := base64.StdEncoding.DecodeString("J00AKedAPAET8s1AQEB8AAADAAQAAAMAoMkABpeAAnjX//Ao")

	s := h264.DecodeSPS(sd)
	if w, h := s.Size(); w != 640 || h != 360 {
		t.Fatalf("sd size = %dx%d, want 640x360", w, h)
	}
	if !isSD(s) {
		t.Fatal("isSD(sd) = false, want true")
	}

	s = h264.DecodeSPS(hd)
	if w, h := s.Size(); w != 1920 || h != 1080 {
		t.Fatalf("hd size = %dx%d, want 1920x1080", w, h)
	}
	if isSD(s) {
		t.Fatal("isSD(hd) = true, want false")
	}

	if isSD(nil) {
		t.Fatal("isSD(nil) = true, want false")
	}
}

func TestFirstNALU(t *testing.T) {
	if got := firstNALU([]byte{0, 0, 0, 3, 0x67, 1, 2, 0, 0, 0, 1, 0x68}); !bytes.Equal(got, []byte{0x67, 1, 2}) {
		t.Fatalf("firstNALU = %x, want 670102", got)
	}
	if got := firstNALU([]byte{0, 0, 0, 9, 0x67}); got != nil {
		t.Fatalf("firstNALU(short NALU) = %x, want nil", got)
	}
	if got := firstNALU([]byte{0, 0}); got != nil {
		t.Fatalf("firstNALU(short) = %x, want nil", got)
	}
}
