package creds

import (
	"bytes"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/rs/zerolog"
)

func isolateTestSecrets(t *testing.T) {
	t.Helper()

	// Secrets are process-wide, restore them after each test.
	secretsMu.Lock()
	saved := secrets
	secrets = nil
	secretsReplacer = nil
	secretsMu.Unlock()

	t.Cleanup(func() {
		secretsMu.Lock()
		secrets = saved
		secretsReplacer = nil
		secretsMu.Unlock()
	})
}

func TestStringOverlappingSecrets(t *testing.T) {
	isolateTestSecrets(t)

	// the shorter secret is added first, without sorting it would be replaced first
	AddSecret("secret")
	AddSecret("secret-token")

	s := SecretString("http://192.168.1.123/api?key=secret-token")
	if got := s; got != "http://192.168.1.123/api?key=***" {
		t.Fatalf("s = %q, want %q", got, "http://192.168.1.123/api?key=***")
	}
}

func TestString(t *testing.T) {
	isolateTestSecrets(t)

	AddSecret("admin")
	AddSecret("pa$$word")

	s := SecretString("rtsp://admin:pa$$word@192.168.1.123/stream1")
	if got := s; got != "rtsp://***@192.168.1.123/stream1" {
		t.Fatalf("s = %q, want %q", got, "rtsp://***@192.168.1.123/stream1")
	}

	s = SecretString("http://192.168.1.123/cgi?user=admin&pwd=pa$$word")
	if got := s; got != "http://192.168.1.123/cgi?user=***&pwd=***" {
		t.Fatalf("s = %q, want %q", got, "http://192.168.1.123/cgi?user=***&pwd=***")
	}
}

func TestStripUserinfo(t *testing.T) {
	isolateTestSecrets(t)

	s := `streams:
  test:
    - ffmpeg:rtsp://username:password@10.1.2.3:554/stream1
    - ffmpeg:rtsp://10.1.2.3:554/stream1@#video=copy
`
	s = SecretString(s)
	if got := s; got != `streams:
  test:
    - ffmpeg:rtsp://***@10.1.2.3:554/stream1
    - ffmpeg:rtsp://10.1.2.3:554/stream1@#video=copy
` {
		t.Fatalf("s = %q, want %q", got, `streams:
  test:
    - ffmpeg:rtsp://***@10.1.2.3:554/stream1
    - ffmpeg:rtsp://10.1.2.3:554/stream1@#video=copy
`)
	}
}

func TestStripUserinfoWithAt(t *testing.T) {
	isolateTestSecrets(t)

	// url.Parse splits userinfo at the last @ of the authority
	for s, want := range map[string]string{
		"rtsp://user:p@ss@10.1.2.3/stream":            "rtsp://***@10.1.2.3/stream",
		"rtsp://user:p@ss@10.1.2.3:554/stream":        "rtsp://***@10.1.2.3:554/stream",
		"ffmpeg:rtsp://user:p@ss@10.1.2.3#video=copy": "ffmpeg:rtsp://***@10.1.2.3#video=copy",
		"rtsp://a:b@h1,rtsp://c:d@h2":                 "rtsp://***@h1,rtsp://***@h2",
		"rtsp://u:p@h?mail=user@example.com":          "rtsp://***@h?mail=user@example.com",
		`{"url":"rtsp://u:p@h/x","owner":"a@b"}`:      `{"url":"rtsp://***@h/x","owner":"a@b"}`,
		"rtsp://u:p@ss@h1/a rtsp://h2/b owner a@b":    "rtsp://***@h1/a rtsp://h2/b owner a@b",
	} {
		if got := SecretString(s); got != want {
			t.Errorf("SecretString(%q) = %q, want %q", s, got, want)
		}
	}
}

func TestStripUserinfoWithAtSecrets(t *testing.T) {
	isolateTestSecrets(t)

	AddSecret("p@ss")
	AddSecret("token@private-suffix")
	AddSecret("me@mail.com")

	// a secret with @ after a URL without a path must be masked as a whole
	for s, want := range map[string]string{
		"rtsp://user:p@ss@10.1.2.3/stream":             "rtsp://***@10.1.2.3/stream",
		"['rtsp://u:p@host','token@private-suffix']":   "['rtsp://***@host','***']",
		"rtsp://u:p@host,token@private-suffix":         "rtsp://***@host,***",
		"rtsp://u:p@h;me@mail.com":                     "rtsp://***@h;***",
		"rtsp://u:p@ss@h?mail=me@mail.com&x=token@a.b": "rtsp://***@h?mail=***&x=token@a.b",
	} {
		if got := SecretString(s); got != want {
			t.Errorf("SecretString(%q) = %q, want %q", s, got, want)
		}
	}
}

type recordWriter struct {
	writes []string
}

func (r *recordWriter) Write(b []byte) (int, error) {
	r.writes = append(r.writes, string(b))
	return len(b), nil
}

func TestSecretWriterSingleWrite(t *testing.T) {
	isolateTestSecrets(t)

	AddSecret("pa$$word")

	rec := &recordWriter{}
	w := SecretWriter(rec)

	b := []byte(`{"level":"info","message":"url rtsp://admin:pa$$word@host/stream token pa$$word end"}` + "\n")
	n, err := w.Write(b)

	if err != nil {
		t.Fatal(err)
	}
	if want, got := len(b), n; got != want {
		t.Fatalf("n = %v, want %v", got, want)
	}

	// zerolog expects exactly one complete event per Write call.
	if want, got := []string{
		`{"level":"info","message":"url rtsp://***@host/stream token *** end"}` + "\n",
	}, rec.writes; !((got == nil) == (want == nil) && slices.Equal(got, want)) {
		t.Fatalf("rec.writes = %v, want %v", got, want)
	}
}

func TestSecretWriterZerolog(t *testing.T) {
	isolateTestSecrets(t)

	AddSecret("pa$$word")

	var out bytes.Buffer
	console := zerolog.ConsoleWriter{Out: &out, NoColor: true}
	logger := zerolog.New(SecretWriter(console))

	logger.Info().Str("token", "pa$$word").Msg("secret pa$$word in message")

	if got, part := out.String(), "secret *** in message"; !strings.Contains(got, part) {
		t.Fatalf("out.String() = %q, want to contain %q", got, part)
	}
	if got, part := out.String(), "token=***"; !strings.Contains(got, part) {
		t.Fatalf("out.String() = %q, want to contain %q", got, part)
	}
	if got, part := out.String(), "pa$$word"; strings.Contains(got, part) {
		t.Fatalf("out.String() = %q, want to not contain %q", got, part)
	}
}

func TestSecretResponse(t *testing.T) {
	isolateTestSecrets(t)

	AddSecret("pa$$word")

	rec := httptest.NewRecorder()
	b := []byte("pa$$word pa$$word")

	n, err := SecretResponse(rec).Write(b)

	if err != nil {
		t.Fatal(err)
	}

	// Write must return the original input length, not the masked length.
	if want, got := len(b), n; got != want {
		t.Fatalf("n = %v, want %v", got, want)
	}
	if got := rec.Body.String(); got != "*** ***" {
		t.Fatalf("rec.Body.String() = %q, want %q", got, "*** ***")
	}
}
