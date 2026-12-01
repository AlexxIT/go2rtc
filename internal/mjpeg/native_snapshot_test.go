package mjpeg

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/AlexxIT/go2rtc/internal/streams"
	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/hap"
	"github.com/pion/rtp"
)

type nativeSnapshotCamera struct {
	source           string
	image            []byte
	calls            atomic.Int32
	closed           chan struct{}
	status           int
	hold             bool
	holdVerification bool
	verifying        chan struct{}
	delay            time.Duration
	requested        chan struct{}
}

func snapshotJPEG(t *testing.T) []byte {
	t.Helper()
	var out bytes.Buffer
	if err := jpeg.Encode(&out, image.NewRGBA(image.Rect(0, 0, 2, 2)), nil); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

func snapshotCamera(t *testing.T, status int) *nativeSnapshotCamera {
	t.Helper()
	devicePublic, devicePrivate, _ := ed25519.GenerateKey(rand.Reader)
	clientPublic, clientPrivate, _ := ed25519.GenerateKey(rand.Reader)
	camera := &nativeSnapshotCamera{image: snapshotJPEG(t), closed: make(chan struct{}, 20), requested: make(chan struct{}, 20), verifying: make(chan struct{}, 20), status: status}
	server := &hap.Server{DeviceID: "AA:BB:CC:DD:EE:FF", DevicePrivate: devicePrivate, GetClientPublic: func(string) []byte { return clientPublic }}
	httpServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, rw, err := w.(http.Hijacker).Hijack()
		if err != nil {
			return
		}
		defer conn.Close()
		r.Body = io.NopCloser(rw)
		if camera.holdVerification {
			_, _ = io.CopyN(io.Discard, rw, r.ContentLength)
			camera.verifying <- struct{}{}
			_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
			_, err = rw.ReadByte()
			if errors.Is(err, io.EOF) {
				camera.closed <- struct{}{}
			}
			return
		}
		_, key, err := server.PairVerify(r, rw)
		if err != nil {
			return
		}
		encrypted, err := hap.NewConn(conn, rw, key, false)
		if err != nil {
			return
		}
		reader := bufio.NewReader(encrypted)
		request, err := http.ReadRequest(reader)
		if err != nil {
			return
		}
		if request.Method != http.MethodPost || request.URL.Path != hap.PathResource {
			return
		}
		_, _ = io.Copy(io.Discard, request.Body)
		camera.calls.Add(1)
		camera.requested <- struct{}{}
		if camera.delay > 0 {
			time.Sleep(camera.delay)
		}
		if camera.hold {
			_ = conn.SetReadDeadline(time.Now().Add(15 * time.Second))
			_, err = reader.ReadByte()
			if errors.Is(err, io.EOF) {
				camera.closed <- struct{}{}
			}
			return
		}
		response := &http.Response{StatusCode: camera.status, ProtoMajor: 1, ProtoMinor: 1, Header: http.Header{"Content-Type": {"image/jpeg"}}, Body: io.NopCloser(bytes.NewReader(camera.image)), ContentLength: int64(len(camera.image))}
		if err = response.Write(encrypted); err != nil {
			return
		}
		_ = conn.SetReadDeadline(time.Now().Add(time.Second * 3))
		_, err = reader.ReadByte()
		if errors.Is(err, io.EOF) {
			camera.closed <- struct{}{}
		}
	}))
	t.Cleanup(httpServer.Close)
	camera.source = fmt.Sprintf("homekit://%s?device_id=%s&device_public=%x&client_id=fixture&client_private=%x", strings.TrimPrefix(httpServer.URL, "http://"), server.DeviceID, devicePublic, clientPrivate)
	return camera
}

func snapshotStream(t *testing.T, source string) string {
	t.Helper()
	name := t.Name()
	streams.HandleFunc("homekit", func(string) (core.Producer, error) {
		return nil, errors.New("video producer must not be needed for native image")
	})
	if _, err := streams.New(name, source); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { streams.Delete(name) })
	return name
}

func TestHomeKitSnapshotDoesNotRequireVideo(t *testing.T) {
	camera := snapshotCamera(t, http.StatusOK)
	name := snapshotStream(t, camera.source)
	w := httptest.NewRecorder()
	handlerKeyframe(w, httptest.NewRequest("GET", "/api/frame.jpeg?src="+url.QueryEscape(name), nil))
	if w.Code != http.StatusOK || !bytes.Equal(w.Body.Bytes(), camera.image) {
		t.Fatalf("native image missing: status=%d bytes=%d", w.Code, w.Body.Len())
	}
	if camera.calls.Load() != 1 {
		t.Fatalf("resource calls=%d", camera.calls.Load())
	}
	select {
	case <-camera.closed:
	case <-time.After(time.Second):
		t.Fatal("snapshot HAP connection left open")
	}
}

func TestHomeKitSnapshotsParallelAndCached(t *testing.T) {
	camera := snapshotCamera(t, http.StatusOK)
	name := snapshotStream(t, camera.source)
	var wg sync.WaitGroup
	for range 3 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			w := httptest.NewRecorder()
			handlerKeyframe(w, httptest.NewRequest("GET", "/api/frame.jpeg?src="+url.QueryEscape(name), nil))
			if w.Code != 200 || !bytes.Equal(w.Body.Bytes(), camera.image) {
				t.Errorf("parallel native image failed: %d", w.Code)
			}
		}()
	}
	wg.Wait()
	if camera.calls.Load() != 3 {
		t.Fatalf("parallel requests=%d", camera.calls.Load())
	}
	for range 2 {
		w := httptest.NewRecorder()
		handlerKeyframe(w, httptest.NewRequest("GET", "/api/frame.jpeg?src="+url.QueryEscape(name)+"&cache=1m", nil))
		if w.Code != 200 || !bytes.Equal(w.Body.Bytes(), camera.image) {
			t.Fatal("cached native image failed")
		}
	}
	if camera.calls.Load() != 4 {
		t.Fatalf("cache did not reuse image: calls=%d", camera.calls.Load())
	}
	for range 4 {
		select {
		case <-camera.closed:
		case <-time.After(time.Second):
			t.Fatal("parallel snapshot left HAP connection open")
		}
	}
}

func TestHomeKitImageTransformsKeepOriginalPath(t *testing.T) {
	camera := snapshotCamera(t, http.StatusOK)
	name := snapshotStream(t, camera.source)
	for _, query := range []string{"width=10", "height=10", "w=10", "h=10", "rotate=90", "hardware=vaapi", "hw=vaapi"} {
		w := httptest.NewRecorder()
		handlerKeyframe(w, httptest.NewRequest("GET", "/api/frame.jpeg?src="+url.QueryEscape(name)+"&"+query, nil))
	}
	if camera.calls.Load() != 0 {
		t.Fatal("transformed image bypassed original conversion path")
	}
}

type snapshotFallbackProducer struct {
	core.Connection
	image   []byte
	stopped chan struct{}
	once    sync.Once
}

func (p *snapshotFallbackProducer) Start() error {
	p.Receivers[0].WriteRTP(&rtp.Packet{Payload: p.image})
	<-p.stopped
	return nil
}
func (p *snapshotFallbackProducer) Stop() error {
	p.once.Do(func() { close(p.stopped) })
	return p.Connection.Stop()
}

func TestHomeKitImageFailurePreservesFallback(t *testing.T) {
	for _, invalid := range []bool{false, true} {
		t.Run(fmt.Sprint(invalid), func(t *testing.T) {
			camera := snapshotCamera(t, http.StatusBadRequest)
			if invalid {
				camera.status = http.StatusOK
				camera.image = []byte("not a JPEG")
			}
			fallback := snapshotJPEG(t)
			name := snapshotStream(t, camera.source)
			streams.HandleFunc("homekit", func(string) (core.Producer, error) {
				return &snapshotFallbackProducer{Connection: core.Connection{Medias: []*core.Media{{Kind: core.KindVideo, Direction: core.DirectionRecvonly, Codecs: []*core.Codec{{Name: core.CodecJPEG, PayloadType: core.PayloadTypeRAW}}}}}, image: fallback, stopped: make(chan struct{})}, nil
			})
			w := httptest.NewRecorder()
			handlerKeyframe(w, httptest.NewRequest("GET", "/api/frame.jpeg?src="+url.QueryEscape(name), nil))
			if camera.calls.Load() != 1 || w.Code != 200 || !bytes.Equal(w.Body.Bytes(), fallback) {
				t.Fatalf("fallback image failed: status=%d calls=%d", w.Code, camera.calls.Load())
			}
		})
	}
}

func TestCanceledHomeKitImageDoesNotStartVideo(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	camera := snapshotCamera(t, http.StatusOK)
	name := snapshotStream(t, camera.source)
	w := httptest.NewRecorder()
	r := httptest.NewRequest("GET", "/api/frame.jpeg?src="+url.QueryEscape(name), nil).WithContext(ctx)
	handlerKeyframe(w, r)
	if camera.calls.Load() != 0 {
		t.Fatal("canceled request reached camera")
	}
}

func TestCanceledHomeKitImageClosesPendingResource(t *testing.T) {
	camera := snapshotCamera(t, http.StatusOK)
	camera.hold = true
	name := snapshotStream(t, camera.source)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	go func() {
		defer close(done)
		handlerKeyframe(httptest.NewRecorder(), httptest.NewRequest("GET", "/api/frame.jpeg?src="+url.QueryEscape(name), nil).WithContext(ctx))
	}()
	select {
	case <-camera.requested:
	case <-time.After(5 * time.Second):
		t.Fatal("native resource request did not start")
	}
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("canceled snapshot handler remained blocked")
	}
	select {
	case <-camera.closed:
	case <-time.After(time.Second):
		t.Fatal("pending resource connection remained open")
	}
}

func TestVerifiedSnapshotConnectionDoesNotRetainHandshakeDeadline(t *testing.T) {
	camera := snapshotCamera(t, http.StatusOK)
	camera.delay = hap.ConnDeadline + 100*time.Millisecond
	name := snapshotStream(t, camera.source)
	w := httptest.NewRecorder()
	handlerKeyframe(w, httptest.NewRequest("GET", "/api/frame.jpeg?src="+url.QueryEscape(name), nil))
	if w.Code != http.StatusOK || !bytes.Equal(w.Body.Bytes(), camera.image) {
		t.Fatal("verified connection kept handshake deadline")
	}
}

func TestCanceledHomeKitImageClosesPendingVerification(t *testing.T) {
	camera := snapshotCamera(t, http.StatusOK)
	camera.holdVerification = true
	name := snapshotStream(t, camera.source)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	go func() {
		defer close(done)
		handlerKeyframe(httptest.NewRecorder(), httptest.NewRequest("GET", "/api/frame.jpeg?src="+url.QueryEscape(name), nil).WithContext(ctx))
	}()
	select {
	case <-camera.verifying:
	case <-time.After(8 * time.Second):
		t.Fatal("verification did not start")
	}
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("canceled verification kept handler blocked")
	}
	select {
	case <-camera.closed:
	case <-time.After(time.Second):
		t.Fatal("canceled verification left socket open")
	}
}

func TestHomeKitImageTimeoutReturnsErrorStatus(t *testing.T) {
	camera := snapshotCamera(t, http.StatusOK)
	camera.hold = true
	name := snapshotStream(t, camera.source)
	w := httptest.NewRecorder()
	handlerKeyframe(w, httptest.NewRequest("GET", "/api/frame.jpeg?src="+url.QueryEscape(name)+"&timeout=5s", nil))
	if w.Code != http.StatusGatewayTimeout {
		t.Fatalf("timed out snapshot returned status %d, want 504", w.Code)
	}
	if camera.calls.Load() != 1 {
		t.Fatal("fixture did not reach native resource request")
	}
}

func TestFilteredHomeKitImageKeepsOriginalPath(t *testing.T) {
	camera := snapshotCamera(t, http.StatusOK)
	name := snapshotStream(t, camera.source+"#maxwidth=640")
	w := httptest.NewRecorder()
	handlerKeyframe(w, httptest.NewRequest("GET", "/api/frame.jpeg?src="+url.QueryEscape(name), nil))
	if camera.calls.Load() != 0 {
		t.Fatal("native snapshot bypassed source filter")
	}
}

func TestNonHomeKitImageKeepsOriginalPath(t *testing.T) {
	image := snapshotJPEG(t)
	streams.HandleFunc("snapshotfixture", func(string) (core.Producer, error) {
		return &snapshotFallbackProducer{Connection: core.Connection{Medias: []*core.Media{{Kind: core.KindVideo, Direction: core.DirectionRecvonly, Codecs: []*core.Codec{{Name: core.CodecJPEG, PayloadType: core.PayloadTypeRAW}}}}}, image: image, stopped: make(chan struct{})}, nil
	})
	name := t.Name()
	if _, err := streams.New(name, "snapshotfixture://camera"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { streams.Delete(name) })
	w := httptest.NewRecorder()
	handlerKeyframe(w, httptest.NewRequest("GET", "/api/frame.jpeg?src="+url.QueryEscape(name), nil))
	if w.Code != 200 || !bytes.Equal(w.Body.Bytes(), image) {
		t.Fatal("non-HomeKit snapshot changed")
	}
}
