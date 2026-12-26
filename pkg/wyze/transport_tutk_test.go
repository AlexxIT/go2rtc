package wyze

import "testing"

func TestParseHLType(t *testing.T) {
	for in, want := range map[string]uint32{
		"":      0x100, // IOTYPE_USER_DEFINED_START
		"0x6":   0x06,
		"256":   0x100,
		"bogus": 0x100,
	} {
		if got := parseHLType(in); got != want {
			t.Errorf("parseHLType(%q) = 0x%x, want 0x%x", in, got, want)
		}
	}
}
