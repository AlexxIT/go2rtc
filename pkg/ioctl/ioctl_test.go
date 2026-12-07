package ioctl

import (
	"runtime"
	"testing"
)

func TestIO(t *testing.T) {
	// SNDRV_PCM_IOCTL_INFO uses _IOR('A', 0x01, struct snd_pcm_info).
	// MIPS swaps the read and write direction bits.
	wantRead, wantWrite := uintptr(0x81204101), uintptr(0x41204101)
	if runtime.GOARCH == "mipsle" {
		wantRead, wantWrite = wantWrite, wantRead
	}

	for _, tt := range []struct {
		name string
		got  uintptr
		want uintptr
	}{
		{"IOR", IOR('A', 0x01, 288), wantRead},
		{"IOW", IOW('A', 0x01, 288), wantWrite},
		{"IORW", IORW('A', 0x01, 288), 0xc1204101},
	} {
		if tt.got != tt.want {
			t.Errorf("%s = %#x, want %#x", tt.name, tt.got, tt.want)
		}
	}
}

func TestStr(t *testing.T) {
	for _, tt := range []struct {
		input []byte
		want  string
	}{
		{nil, ""},
		{[]byte("abc"), "abc"},
		{[]byte("abc\x00def"), "abc"},
		{[]byte("\x00abc"), ""},
	} {
		if got := Str(tt.input); got != tt.want {
			t.Errorf("Str(%q) = %q, want %q", tt.input, got, tt.want)
		}
	}
}
