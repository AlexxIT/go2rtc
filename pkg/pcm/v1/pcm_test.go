package v1

import (
	"testing"

	v2 "github.com/AlexxIT/go2rtc/pkg/pcm"
)

func TestPCMUtoPCM(t *testing.T) {
	for pcmu := byte(0); pcmu < 255; pcmu++ {
		pcm1 := MuLawDecompressTable[pcmu]
		pcm2 := v2.PCMUtoPCM(pcmu)
		if want, got := pcm1, pcm2; got != want {
			t.Fatalf("pcm2 = %v, want %v", got, want)
		}
	}
}

func TestPCMAtoPCM(t *testing.T) {
	for pcma := byte(0); pcma < 255; pcma++ {
		pcm1 := ALawDecompressTable[pcma]
		pcm2 := v2.PCMAtoPCM(pcma)
		if want, got := pcm1, pcm2; got != want {
			t.Fatalf("pcm2 = %v, want %v", got, want)
		}
	}
}

func TestPCMtoPCMU(t *testing.T) {
	for pcm := int16(-32767); pcm < 32767; pcm++ {
		pcmu1 := LinearToMuLawSample(pcm)
		pcmu2 := v2.PCMtoPCMU(pcm)
		if want, got := pcmu1, pcmu2; got != want {
			t.Fatalf("pcmu2 = %v, want %v", got, want)
		}
	}
}

func TestPCMtoPCMA(t *testing.T) {
	for pcm := int16(-32767); pcm < 32767; pcm++ {
		pcma1 := LinearToALawSample(pcm)
		pcma2 := v2.PCMtoPCMA(pcm)
		if want, got := pcma1, pcma2; got != want {
			t.Fatalf("pcma2 = %v, want %v", got, want)
		}
	}
}
