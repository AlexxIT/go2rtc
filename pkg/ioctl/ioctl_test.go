package ioctl

import (
	"runtime"
	"testing"
)

func TestIOR(t *testing.T) {
	// #define SNDRV_PCM_IOCTL_INFO		_IOR('A', 0x01, struct snd_pcm_info)
	if runtime.GOARCH == "arm64" {
		c := IOR('A', 0x01, 288)
		if got := c; got != uintptr(0x81204101) {
			t.Fatalf("c = %v, want %v", got, uintptr(0x81204101))
		}
	}
}
