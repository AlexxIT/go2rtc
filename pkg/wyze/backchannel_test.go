package wyze

import (
	"testing"

	"github.com/AlexxIT/go2rtc/pkg/tutk"
)

func TestPCMFrameBytes(t *testing.T) {
	tests := []struct {
		name  string
		codec byte
		want  int
	}{
		{"PCML", tutk.CodecPCML, 320},
		{"PCMU", tutk.CodecPCMU, 160},
		{"AACADTS", tutk.CodecAACADTS, 0},
	}
	for _, tt := range tests {
		samples := uint32(160)
		if tt.codec == tutk.CodecAACADTS {
			samples = 1024
		}
		if got := pcmFrameBytes(tt.codec, samples, 1); got != tt.want {
			t.Errorf("pcmFrameBytes(%s) = %d, want %d", tt.name, got, tt.want)
		}
	}
}

func TestSplitFrames(t *testing.T) {
	got := splitFrames(make([]byte, 640), 320)
	if len(got) != 2 || len(got[0]) != 320 {
		t.Fatalf("split 640/320: %d chunks, first %d, want 2 chunks of 320", len(got), len(got[0]))
	}
	got = splitFrames(make([]byte, 700), 320)
	if len(got) != 3 || len(got[2]) != 60 {
		t.Fatalf("split 700/320: %d chunks, last %d, want 3 chunks, last 60", len(got), len(got[len(got)-1]))
	}
	if got = splitFrames(make([]byte, 100), 0); len(got) != 1 {
		t.Fatalf("split 100/0: %d chunks, want 1", len(got))
	}
}

func TestBackchannelRate(t *testing.T) {
	tests := []struct {
		name  string
		codec byte
		rate  uint32
		want  uint32
	}{
		{"PCML 8k", tutk.CodecPCML, 8000, 16000},
		{"PCML 16k", tutk.CodecPCML, 16000, 16000},
		{"PCMU 8k", tutk.CodecPCMU, 8000, 8000},
		{"AACADTS 16k", tutk.CodecAACADTS, 16000, 16000},
	}
	for _, tt := range tests {
		if got := backchannelRate(tt.codec, tt.rate); got != tt.want {
			t.Errorf("backchannelRate(%s) = %d, want %d", tt.name, got, tt.want)
		}
	}
}
