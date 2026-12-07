package kasa

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/AlexxIT/go2rtc/pkg/core"
)

func TestGetTimestampKeepsFramesApart(t *testing.T) {
	at := func(stamp string) float64 {
		h := http.Header{}
		h.Set("X-Timestamp", stamp)
		return GetTimestamp(h)
	}

	if d := at("3000000.133") - at("3000000.066"); d < 0.066 || d > 0.068 {
		t.Fatalf("frames stamped 67 ms apart came out %.3f s apart", d)
	}
}

func TestGetTimestampFallbackKeepsSubseconds(t *testing.T) {
	before := time.Now()
	ts := GetTimestamp(make(http.Header))
	after := time.Now()

	if got := time.Unix(0, int64(ts*float64(time.Second))); got.Before(before.Add(-time.Microsecond)) || got.After(after.Add(time.Microsecond)) {
		t.Fatalf("fallback timestamp %v is outside [%v, %v]", got, before, after)
	}
}

func TestProbeReplay(t *testing.T) {
	video := []byte{0, 0, 0, 1, 0x67, 0x64, 0, 0x1f, 0xac, 0x24, 0, 0, 0, 1, 0x68, 0xee, 0x32, 0xc8, 0xb0}
	var stream bytes.Buffer
	part := func(mime string, ts int, payload []byte) {
		fmt.Fprintf(&stream, "--frame\r\nContent-Type: %s\r\nContent-Length: %d\r\nX-Timestamp: %d\r\n\r\n", mime, len(payload), ts)
		stream.Write(payload)
		stream.WriteString("\r\n")
	}
	part(MimeG711U, 1, []byte{1, 2})
	part(MimeVideo, 2, video)
	part(MimeG711U, 3, []byte{3, 4})
	// Go's HTTP/1.0 parser ignores chunked framing, as used by some Kasa cameras.
	for _, chunked := range []bool{false, true} {
		t.Run(fmt.Sprintf("chunked=%t", chunked), func(t *testing.T) {
			s := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				conn, rw, err := w.(http.Hijacker).Hijack()
				if err != nil {
					t.Error(err)
					return
				}
				defer conn.Close()
				fmt.Fprint(rw, "HTTP/1.0 200 OK\r\nContent-Type: multipart/x-mixed-replace; boundary=frame\r\n")
				if chunked {
					fmt.Fprintf(rw, "Transfer-Encoding: chunked\r\n\r\n%x\r\n%s\r\n0\r\n\r\n", stream.Len(), stream.Bytes())
				} else {
					fmt.Fprintf(rw, "\r\n%s", stream.Bytes())
				}
				if err = rw.Flush(); err != nil {
					t.Error(err)
				}
			}))
			defer s.Close()

			prod, err := Dial(s.URL)
			if err != nil {
				t.Fatal(err)
			}
			defer prod.Stop()
			if len(prod.Medias) != 2 {
				t.Fatalf("medias = %v, want two tracks", prod.Medias)
			}
			var packets []*core.Packet
			for _, media := range prod.Medias {
				track, err := prod.GetTrack(media, media.Codecs[0])
				if err != nil {
					t.Fatal(err)
				}
				track.Input = func(pkt *core.Packet) { packets = append(packets, pkt) }
			}
			if err = prod.Start(); !errors.Is(err, io.EOF) {
				t.Fatal(err)
			}
			if len(packets) != 3 {
				t.Fatalf("packets = %d, want 3", len(packets))
			}
			if !bytes.Equal(packets[0].Payload, []byte{1, 2}) || !bytes.Equal(packets[2].Payload, []byte{3, 4}) {
				t.Fatal("audio packets lost or reordered")
			}
			if packets[0].Timestamp != 8000 || packets[1].Timestamp != 180000 || packets[2].Timestamp != 24000 {
				t.Fatal("unexpected timestamps")
			}
		})
	}
}

func TestProbeHeaderLimit(t *testing.T) {
	s := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Without a probe input limit, these valid multipart headers and bodies
		// would be accepted despite exceeding the probe budget.
		fmt.Fprintf(w, "--frame\r\nX-Long: %s\r\nContent-Type: %s\r\nContent-Length: 1\r\n\r\na\r\n", strings.Repeat("x", core.ProbeSize), MimeG711U)
		fmt.Fprintf(w, "--frame\r\nContent-Type: %s\r\nContent-Length: 5\r\n\r\n\x00\x00\x00\x01\x65\r\n", MimeVideo)
	}))
	defer s.Close()

	prod, err := Dial(s.URL)
	if prod != nil {
		_ = prod.Stop()
	}
	if err == nil {
		t.Fatal("expected probe input limit error")
	}
}
