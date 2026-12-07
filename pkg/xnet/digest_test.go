package xnet

import (
	"crypto/sha256"
	"encoding/hex"
	"net/url"
	"strings"
	"testing"
)

func TestDigestURI(t *testing.T) {
	user := url.UserPassword("user", "pass")
	for _, uri := range []string{"/stream?channel=1", "rtsp://camera/stream"} {
		header, err := DigestAuth("GET", uri, user, `Digest realm="camera", nonce="test"`)
		if err != nil {
			t.Fatal(err)
		}
		want := HexMD5(HexMD5("user", "camera", "pass"), "test", HexMD5("GET", uri))
		if !strings.Contains(header, `response="`+want+`"`) || !strings.Contains(header, `uri="`+uri+`"`) {
			t.Fatalf("header = %s", header)
		}
	}
}

func TestDigestAlgorithms(t *testing.T) {
	user := url.UserPassword("user", "pass")
	for _, algo := range []string{"MD5", "MD5-sess", "SHA-256", "SHA-256-sess"} {
		t.Run(algo, func(t *testing.T) {
			challenge := `dIgEsT realm="cam,era", nonce="test", qop="auth-int, auth", opaque="a,b", algorithm=` + algo
			header, err := DigestAuth("GET", "/stream", user, challenge)
			if err != nil {
				t.Fatal(err)
			}
			p, err := parseDigest(header)
			if err != nil {
				t.Fatal(err)
			}
			if p["opaque"] != "a,b" || p["qop"] != "auth" || p["nc"] != "00000001" || p["algorithm"] != algo || len(p["cnonce"]) != 32 {
				t.Fatalf("header = %s", header)
			}
			hash := HexMD5
			if strings.HasPrefix(algo, "SHA") {
				hash = func(s ...string) string {
					b := sha256.Sum256([]byte(strings.Join(s, ":")))
					return hex.EncodeToString(b[:])
				}
			}
			ha1 := hash("user", "cam,era", "pass")
			if strings.HasSuffix(algo, "-sess") {
				ha1 = hash(ha1, "test", p["cnonce"])
			}
			want := hash(ha1, "test", "00000001", p["cnonce"], "auth", hash("GET", "/stream"))
			if p["response"] != want {
				t.Fatalf("response = %s, want %s", p["response"], want)
			}
		})
	}
}

func TestDigestInvalidChallenge(t *testing.T) {
	user := url.UserPassword("user", "pass")
	for _, challenge := range []string{
		`Basic realm="camera"`,
		`Digest realm="camera"`,
		`Digest nonce="test"`,
		`Digest realm="camera", nonce="test", algorithm=unknown`,
		`Digest realm="camera", nonce="test", algorithm=-sess`,
		`Digest realm="camera", nonce="test", qop="auth-int"`,
		`Digest realm="camera", nonce="test`,
	} {
		if _, err := DigestAuth("GET", "/", user, challenge); err == nil {
			t.Errorf("accepted %s", challenge)
		}
	}
}
