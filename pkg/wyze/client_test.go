package wyze

import (
	"bytes"
	"regexp"
	"testing"

	"github.com/AlexxIT/go2rtc/pkg/tutk"
)

// TestGenerateChallengeResponse pins the three authentication status branches
// (default fixed key, 16-char ENR, 32-char ENR with pre-decrypt) so a future
// refactor can't silently swap them. An auth regression would lock every user
// out of their cameras.
func TestGenerateChallengeResponse(t *testing.T) {
	challenge := []byte("0123456789ABCDEF") // 16 bytes
	enr := "ABCDEFGHIJKLMNOPQRSTUVWXYZ012345"

	t.Run("status 1 uses fixed FFFF key", func(t *testing.T) {
		got := generateChallengeResponse(challenge, enr, statusDefault)
		want := tutk.XXTEADecryptVar(challenge, []byte("FFFFFFFFFFFFFFFF"))
		if !bytes.Equal(got, want) {
			t.Fatalf("response = %x, want %x", got, want)
		}
	})

	t.Run("status 3 uses first 16 ENR chars", func(t *testing.T) {
		got := generateChallengeResponse(challenge, enr, statusENR16)
		want := tutk.XXTEADecryptVar(challenge, []byte(enr[:16]))
		if !bytes.Equal(got, want) {
			t.Fatalf("response = %x, want %x", got, want)
		}
	})

	t.Run("status 6 pre-decrypts with enr[:16] then keys with enr[16:32]", func(t *testing.T) {
		got := generateChallengeResponse(challenge, enr, statusENR32)
		pre := tutk.XXTEADecryptVar(challenge, []byte(enr[:16]))
		want := tutk.XXTEADecryptVar(pre, []byte(enr[16:32]))
		if !bytes.Equal(got, want) {
			t.Fatalf("response = %x, want %x", got, want)
		}
	})
}

func TestHashPassword(t *testing.T) {
	// md5: prefix is passed through verbatim (already triple-hashed).
	for _, in := range []string{"md5:deadbeef", "MD5:deadbeef"} {
		if got := hashPassword(in); got != "deadbeef" {
			t.Fatalf("hashPassword(%q) = %q, want %q", in, got, "deadbeef")
		}
	}

	// Plain password is triple-MD5 hashed to 32 lowercase hex chars.
	got := hashPassword("hunter2")
	if !regexp.MustCompile("^[0-9a-f]{32}$").MatchString(got) {
		t.Fatalf("hashPassword(%q) = %q, want 32 lowercase hex chars", "hunter2", got)
	}
	if again := hashPassword("hunter2"); again != got {
		t.Fatalf("hashPassword not deterministic: %q != %q", again, got)
	}
}

func TestBaseStationCredentials(t *testing.T) {
	c := &Client{enr: "camENR", mac: "aabbccddee01"}
	if c.dtlsEnr() != "camENR" || c.dtlsMac() != "aabbccddee01" {
		t.Fatalf("no parent: dtls creds = %q/%q, want camera's", c.dtlsEnr(), c.dtlsMac())
	}
	if bytes.Contains(c.buildK10000(), []byte("wakeupFlag")) {
		t.Fatal("no parent: K10000 has wakeupFlag")
	}

	c.parentEnr, c.parentMac = "baseENR", "AABBCCDDEE00"
	if c.dtlsEnr() != "baseENR" || c.dtlsMac() != "AABBCCDDEE00" {
		t.Fatalf("parent: dtls creds = %q/%q, want base station's", c.dtlsEnr(), c.dtlsMac())
	}
	if k := c.buildK10000(); !bytes.Contains(k, []byte(`"mac":"AABBCCDDEE01"`)) || !bytes.Contains(k, []byte(`"wakeupFlag":1`)) {
		t.Fatalf("parent: K10000 = %s, want camera MAC and wakeupFlag", k[16:])
	}
}
