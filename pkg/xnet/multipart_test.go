package xnet

import (
	"bufio"
	"bytes"
	"errors"
	"io"
	"strconv"
	"strings"
	"testing"
)

func TestReadMultipartContentLength(t *testing.T) {
	tests := []struct {
		name, headers, data string
		body                []byte
		rest, err           string
	}{
		{"missing", "", "next", nil, "next", "empty part"},
		{"zero", "Content-Length: 0\r\n", "next", nil, "next", "empty part"},
		{"valid", "Content-Length: 4\r\n", "testnext", []byte("test"), "next", ""},
		{"identical lengths", "Content-Length: 4\r\nContent-Length: 4\r\n", "testnext", []byte("test"), "next", ""},
		{"conflicting lengths", "Content-Length: 4\r\nContent-Length: 5\r\n", "next", nil, "next", "conflicting Content-Length"},
		{"negative", "Content-Length: -1\r\n", "next", nil, "next", "invalid Content-Length"},
		{"over limit", "Content-Length: 33554433\r\n", "next", nil, "next", "Content-Length exceeds"},
		{"truncated", "Content-Length: 4\r\n", "tes", nil, "", "unexpected EOF"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := bufio.NewReader(strings.NewReader("--frame\r\nContent-Type: image/jpeg\r\n" + tt.headers + "\r\n" + tt.data))
			header, body, err := ReadMultipart(r)
			if tt.err != "" {
				if err == nil || !strings.Contains(err.Error(), tt.err) {
					t.Fatalf("error = %v, want %q", err, tt.err)
				}
				if header != nil {
					t.Errorf("header = %v, want nil", header)
				}
			} else {
				if err != nil {
					t.Fatal(err)
				}
				if got := header.Get("Content-Type"); got != "image/jpeg" {
					t.Errorf("Content-Type = %q, want image/jpeg", got)
				}
			}
			if !bytes.Equal(body, tt.body) || (body == nil) != (tt.body == nil) {
				t.Errorf("body = %q, want %q", body, tt.body)
			}
			rest, err := io.ReadAll(r)
			if err != nil {
				t.Fatal(err)
			}
			if string(rest) != tt.rest {
				t.Errorf("rest = %q, want %q", rest, tt.rest)
			}
		})
	}
}

func TestReadMultipart(t *testing.T) {
	const first = "\x00\r\n--frame\r\n\xff"
	const second = "abcd"
	r := bufio.NewReader(strings.NewReader(
		"\r\n\r\n--frame\r\n--frame\r\n" +
			"Content-Type: image/jpeg\r\nContent-Length: 13\r\n\r\n" + first +
			"\r\n--data-boundary--\r\n" +
			"Content-Type: audio/g711u\r\nContent-Length: 4\r\nX-Timestamp: 123\r\n\r\n" + second))

	h1, b1, err := ReadMultipart(r)
	if err != nil {
		t.Fatal(err)
	}
	if got := h1.Get("Content-Type"); got != "image/jpeg" {
		t.Errorf("first Content-Type = %q, want image/jpeg", got)
	}

	h2, b2, err := ReadMultipart(r)
	if err != nil {
		t.Fatal(err)
	}
	if got := h2.Get("Content-Type"); got != "audio/g711u" {
		t.Errorf("second Content-Type = %q, want audio/g711u", got)
	}
	if got := h2.Get("X-Timestamp"); got != "123" {
		t.Errorf("X-Timestamp = %q, want 123", got)
	}
	// Reading another part must not overwrite previously returned data.
	if string(b1) != first || string(b2) != second {
		t.Errorf("bodies = %q, %q; want %q, %q", b1, b2, first, second)
	}
	if _, _, err = ReadMultipart(r); !errors.Is(err, io.EOF) {
		t.Errorf("error = %v, want EOF", err)
	}
}

func TestReadMultipartBoundary(t *testing.T) {
	tests := []struct {
		name string
		data string
		want error
	}{
		{"missing", "", io.EOF},
		{"truncated", "--frame", io.EOF},
		{"too long", "--" + strings.Repeat("x", 4096) + "\r\n", bufio.ErrBufferFull},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := bufio.NewReader(strings.NewReader(tt.data))
			if _, _, err := ReadMultipart(r); !errors.Is(err, tt.want) {
				t.Errorf("error = %v, want %v", err, tt.want)
			}
		})
	}
}

func TestReadMultipartInvalid(t *testing.T) {
	for _, data := range []string{
		"not a boundary\r\n",
		"--frame\r\ninvalid header\r\n\r\n",
	} {
		r := bufio.NewReader(strings.NewReader(data))
		if h, b, err := ReadMultipart(r); err == nil || h != nil || b != nil {
			t.Errorf("ReadMultipart(%q) = %v, %q, %v; want nil, nil, error", data, h, b, err)
		}
	}
}

func FuzzReadMultipart(f *testing.F) {
	f.Add([]byte("testnext"), uint16(4), false)
	f.Add([]byte("\r\n--frame\r\n"), uint16(11), true)
	f.Add([]byte("tes"), uint16(4), false)
	f.Add([]byte{}, uint16(0), false)
	f.Fuzz(func(t *testing.T, data []byte, declared uint16, duplicate bool) {
		if len(data) > 4<<10 {
			return
		}
		n := int(declared % 4097)
		wire := "--frame\r\n"
		if duplicate {
			wire += "--frame\r\n"
		}
		wire += "Content-Length: " + strconv.Itoa(n) + "\r\n\r\n"
		r := bufio.NewReader(io.MultiReader(strings.NewReader(wire), bytes.NewReader(data)))
		h, got, err := ReadMultipart(r)
		if n == 0 || n > len(data) {
			if err == nil || h != nil || got != nil {
				t.Fatalf("accepted invalid part of length %d with %d bytes", n, len(data))
			}
			return
		}
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(got, data[:n]) {
			t.Fatalf("part = %x, want %x", got, data[:n])
		}
		rest, err := io.ReadAll(r)
		if err != nil || !bytes.Equal(rest, data[n:]) {
			t.Fatalf("remaining data = %x, error = %v; want %x", rest, err, data[n:])
		}
	})
}
