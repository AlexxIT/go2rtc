// Author: Sergei "svk" Krashevich <svk@svk.su>
package hksv

import (
	"crypto/ed25519"
	"encoding/hex"
	"reflect"
	"regexp"
	"testing"

	"github.com/AlexxIT/go2rtc/pkg/hap"
)

// --- CalcName ---

func TestCalcName_CustomName(t *testing.T) {
	if want, got := "MyCamera", CalcName("MyCamera", "anything"); !reflect.DeepEqual(got, want) {
		t.Fatalf("Equal: got %#v, want %#v", got, want)
	}
}

func TestCalcName_Generated(t *testing.T) {
	name := CalcName("", "camera1")
	if !regexp.MustCompile(`^go2rtc-[0-9A-F]{4}$`).MatchString(name) {
		t.Fatalf("Regexp:  `^go2rtc-[0-9A-F]{4}$`, name")
	}
}

func TestCalcName_Deterministic(t *testing.T) {
	if want, got := CalcName("", "seed"), CalcName("", "seed"); !reflect.DeepEqual(got, want) {
		t.Fatalf("Equal: got %#v, want %#v", got, want)
	}
}

func TestCalcName_DifferentSeeds(t *testing.T) {
	if want, got := CalcName("", "a"), CalcName("", "b"); reflect.DeepEqual(got, want) {
		t.Fatalf("NotEqual: got %#v, want %#v", got, want)
	}
}

// --- CalcDeviceID ---

var macRe = regexp.MustCompile(`^[0-9A-F]{2}(:[0-9A-F]{2}){5}$`)

func TestCalcDeviceID_Generated(t *testing.T) {
	id := CalcDeviceID("", "seed")
	if !macRe.MatchString(id) {
		t.Fatalf("Regexp:  macRe, id")
	}
}

func TestCalcDeviceID_CustomFull(t *testing.T) {
	// Full MAC-length ID returned as-is
	if want, got := "AA:BB:CC:DD:EE:FF", CalcDeviceID("AA:BB:CC:DD:EE:FF", "seed"); !reflect.DeepEqual(got, want) {
		t.Fatalf("Equal: got %#v, want %#v", got, want)
	}
}

func TestCalcDeviceID_CustomShort(t *testing.T) {
	// Short custom ID used as seed instead
	id := CalcDeviceID("short", "seed")
	if !macRe.MatchString(id) {
		t.Fatalf("Regexp:  macRe, id")
	}
	// Should differ from empty seed because "short" is used as seed
	if want, got := CalcDeviceID("", "seed"), id; reflect.DeepEqual(got, want) {
		t.Fatalf("NotEqual: got %#v, want %#v", got, want)
	}
}

func TestCalcDeviceID_Deterministic(t *testing.T) {
	if want, got := CalcDeviceID("", "cam1"), CalcDeviceID("", "cam1"); !reflect.DeepEqual(got, want) {
		t.Fatalf("Equal: got %#v, want %#v", got, want)
	}
}

// --- CalcDevicePrivate ---

func TestCalcDevicePrivate_Generated(t *testing.T) {
	key := CalcDevicePrivate("", "seed")
	if want, got := ed25519.PrivateKeySize, len(key); got != want {
		t.Fatalf("Len: got %#v, want %#v", got, want)
	}
}

func TestCalcDevicePrivate_ValidHex(t *testing.T) {
	// Generate a key, encode to hex, pass back — should get same key
	original := CalcDevicePrivate("", "seed")
	hexStr := hex.EncodeToString(original)
	restored := CalcDevicePrivate(hexStr, "other-seed")
	if want, got := original, restored; !reflect.DeepEqual(got, want) {
		t.Fatalf("Equal: got %#v, want %#v", got, want)
	}
}

func TestCalcDevicePrivate_InvalidHex(t *testing.T) {
	// Invalid hex treated as seed
	key := CalcDevicePrivate("not-hex", "seed")
	if want, got := ed25519.PrivateKeySize, len(key); got != want {
		t.Fatalf("Len: got %#v, want %#v", got, want)
	}
	// "not-hex" is used as seed, not "seed"
	if want, got := CalcDevicePrivate("", "seed"), key; reflect.DeepEqual(got, want) {
		t.Fatalf("NotEqual: got %#v, want %#v", got, want)
	}
}

func TestCalcDevicePrivate_ShortHex(t *testing.T) {
	// Valid hex but too short for ed25519 — treated as seed
	key := CalcDevicePrivate("abcd", "seed")
	if want, got := ed25519.PrivateKeySize, len(key); got != want {
		t.Fatalf("Len: got %#v, want %#v", got, want)
	}
}

func TestCalcDevicePrivate_Deterministic(t *testing.T) {
	if want, got := CalcDevicePrivate("", "x"), CalcDevicePrivate("", "x"); !reflect.DeepEqual(got, want) {
		t.Fatalf("Equal: got %#v, want %#v", got, want)
	}
}

func TestCalcDevicePrivate_SignsCorrectly(t *testing.T) {
	// Verify the generated key is actually usable for signing
	key := ed25519.PrivateKey(CalcDevicePrivate("", "seed"))
	msg := []byte("test message")
	sig := ed25519.Sign(key, msg)
	pub := key.Public().(ed25519.PublicKey)
	if !(ed25519.Verify(pub, msg, sig)) {
		t.Fatalf("True:  ed25519.Verify(pub, msg, sig)")
	}
}

// --- CalcSetupID ---

func TestCalcSetupID(t *testing.T) {
	id := CalcSetupID("seed")
	if !regexp.MustCompile(`^[0-9A-F]{4}$`).MatchString(id) {
		t.Fatalf("Regexp:  `^[0-9A-F]{4}$`, id")
	}
}

func TestCalcSetupID_Deterministic(t *testing.T) {
	if want, got := CalcSetupID("x"), CalcSetupID("x"); !reflect.DeepEqual(got, want) {
		t.Fatalf("Equal: got %#v, want %#v", got, want)
	}
}

func TestCalcSetupID_DifferentSeeds(t *testing.T) {
	if want, got := CalcSetupID("a"), CalcSetupID("b"); reflect.DeepEqual(got, want) {
		t.Fatalf("NotEqual: got %#v, want %#v", got, want)
	}
}

// --- CalcCategoryID ---

func TestCalcCategoryID(t *testing.T) {
	tests := []struct {
		input    string
		expected string
	}{
		{"", hap.CategoryCamera},
		{"camera", hap.CategoryCamera},
		{"bridge", hap.CategoryBridge},
		{"doorbell", hap.CategoryDoorbell},
		{"5", "5"},
		{"17", "17"},
		{"0", hap.CategoryCamera},   // Atoi("0") == 0, not > 0
		{"abc", hap.CategoryCamera}, // unknown string
	}
	for _, tc := range tests {
		t.Run("input="+tc.input, func(t *testing.T) {
			if want, got := tc.expected, CalcCategoryID(tc.input); !reflect.DeepEqual(got, want) {
				t.Fatalf("Equal: got %#v, want %#v", got, want)
			}
		})
	}
}
