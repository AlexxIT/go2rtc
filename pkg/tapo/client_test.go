package tapo

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/md5"
	"errors"
	"io"
	"mime/multipart"
	"net"
	"net/http"
	"net/textproto"
	"os"
	"strconv"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/AlexxIT/go2rtc/pkg/core"
)

// runHandle starts Client.Handle on one end of a net.Pipe, lets write feed the
// other end, and returns the error from Handle (or fails on timeout).
func runHandle(t *testing.T, write func(w *multipart.Writer)) error {
	t.Helper()

	c1, c2 := net.Pipe()
	defer c2.Close()

	c := &Client{
		conn1: c1,
		decrypt: func(b []byte) ([]byte, error) {
			return b, nil
		},
	}
	defer c.Close()

	done := make(chan error, 1)
	go func() { done <- c.Handle() }()

	go func() {
		w := multipart.NewWriter(c2)
		_ = w.SetBoundary("--device-stream-boundary--")
		write(w)
		_ = w.Close()
		_ = c2.Close()
	}()

	select {
	case err := <-done:
		return err
	case <-time.After(2 * time.Second):
		t.Fatal("Handle did not return in time (busy loop?)")
		return nil
	}
}

func addPart(t *testing.T, w *multipart.Writer, length int, body []byte) {
	t.Helper()

	pw, err := w.CreatePart(textproto.MIMEHeader{
		"Content-Type":   {"video/mp2t"},
		"Content-Length": {strconv.Itoa(length)},
	})
	if err != nil {
		return
	}
	_, _ = pw.Write(body)
}

// A part with more bytes than its Content-Length used to make Handle spin.
func TestHandleOversizedPartDoesNotSpin(t *testing.T) {
	err := runHandle(t, func(w *multipart.Writer) {
		addPart(t, w, 2, []byte("abcd"))
	})
	if !errors.Is(err, io.EOF) {
		t.Fatalf("expected io.EOF, got %v", err)
	}
}

func TestHandleNegativeContentLength(t *testing.T) {
	err := runHandle(t, func(w *multipart.Writer) {
		addPart(t, w, -1, nil)
	})
	if err == nil || err.Error() != "invalid Content-Length" {
		t.Fatalf("expected invalid Content-Length error, got %v", err)
	}
}

func TestHandleOversizedContentLength(t *testing.T) {
	err := runHandle(t, func(w *multipart.Writer) {
		addPart(t, w, maxPartSize+1, nil)
	})
	if err, want := err, "Content-Length exceeds"; err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("error = %v, want %v", err, want)
	}
}

func TestHandleShortPartReturnsUnexpectedEOF(t *testing.T) {
	err := runHandle(t, func(w *multipart.Writer) {
		addPart(t, w, 8, []byte("abcd"))
	})
	if !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatalf("expected io.ErrUnexpectedEOF, got %v", err)
	}
}

// A camera can go silent without closing the connection. Handle must
// return so the stream reconnects, but not while a slow part still arrives.
func TestHandlePreviewReadTimeout(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c1, c2 := net.Pipe()
		defer c1.Close()
		defer c2.Close()

		c := &Client{conn1: c1, session1: "preview"}
		done := make(chan error, 1)
		go func() { done <- c.Handle() }()

		w := multipart.NewWriter(c2)
		_ = w.SetBoundary("--device-stream-boundary--")
		addPart(t, w, 188, []byte("abc"))

		// longer than the timeout in total, but data keeps coming
		time.Sleep(core.ConnDeadline * 3 / 4)
		if _, err := c2.Write([]byte("def")); err != nil {
			t.Fatal(err)
		}
		time.Sleep(core.ConnDeadline / 2)
		synctest.Wait()
		select {
		case err := <-done:
			t.Fatalf("Handle stopped while data was arriving: %v", err)
		default:
		}

		select {
		case err := <-done:
			if !errors.Is(err, os.ErrDeadlineExceeded) {
				t.Fatalf("expected a read timeout, got %v", err)
			}
		case <-time.After(core.ConnDeadline):
			t.Fatal("Handle still waits for a silent camera")
		}
	})
}

// A backchannel-only connection gets no stream, so silence is normal.
func TestHandleBackchannelOnlyNoTimeout(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c1, c2 := net.Pipe()
		defer c1.Close()
		defer c2.Close()

		c := &Client{conn1: c1, conn2: c1, session2: "talk"}
		done := make(chan error, 1)
		go func() { done <- c.Handle() }()

		select {
		case err := <-done:
			t.Fatalf("Handle stopped without a stream: %v", err)
		case <-time.After(2 * core.ConnDeadline):
		}
	})
}

func TestDecryptRejectsInvalidBlockSize(t *testing.T) {
	client := newDecryptTestClient(t)

	for _, chunk := range [][]byte{nil, make([]byte, aes.BlockSize-1)} {
		_, err := client.decrypt(chunk)
		if err, want := err, "tapo: invalid encryption"; err == nil || err.Error() != want {
			t.Fatalf("error = %v, want %v", err, want)
		}
	}
}

func TestDecryptRejectsInvalidPaddingSize(t *testing.T) {
	for _, test := range []struct {
		name    string
		padSize byte
	}{
		{name: "zero", padSize: 0},
		{name: "larger than block", padSize: aes.BlockSize + 1},
	} {
		t.Run(test.name, func(t *testing.T) {
			client := newDecryptTestClient(t)
			key := md5.Sum([]byte("test-nonce:test-password"))
			iv := md5.Sum([]byte("test-user:test-nonce"))
			block, err := aes.NewCipher(key[:])
			if err != nil {
				t.Fatal(err)
			}

			plain := make([]byte, aes.BlockSize)
			plain[len(plain)-1] = test.padSize
			chunk := make([]byte, len(plain))
			cipher.NewCBCEncrypter(block, iv[:]).CryptBlocks(chunk, plain)

			_, err = client.decrypt(chunk)
			if err, want := err, "tapo: invalid encryption"; err == nil || err.Error() != want {
				t.Fatalf("error = %v, want %v", err, want)
			}
		})
	}
}

func newDecryptTestClient(t *testing.T) *Client {
	t.Helper()

	res := &http.Response{Header: make(http.Header)}
	res.Header.Set("Key-Exchange", `nonce="test-nonce"`)
	client := &Client{}
	client.newDectypter(res, "vigi", "test-user", "test-password")
	return client
}
