// Author: Sergei "svk" Krashevich <svk@svk.su>
package hksv

import (
	"errors"
	"net"
	"reflect"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/hap"
	"github.com/AlexxIT/go2rtc/pkg/hap/hds"
	"github.com/rs/zerolog"
)

// newTestHKSVSession creates a test hksvSession with connected HDS pairs.
// Returns the session, controller-side HDS session, and the server.
func newTestHKSVSession(t *testing.T, streams *mockStreamProvider) (*hksvSession, *hds.Session, *Server) {
	t.Helper()

	if streams == nil {
		streams = newMockStreamProvider()
	}
	srv := newTestServer(t, func(c *Config) {
		c.Streams = streams
	})

	srv.recordingActive = true
	srv.prebuffer = 0 // This fixture tests the active session, not idle buffering.
	key := []byte(core.RandString(16, 0))
	salt := core.RandString(32, 0)
	c1, c2 := net.Pipe()
	t.Cleanup(func() { c1.Close(); c2.Close() })

	accConn, err := hds.NewConn(c1, key, salt, false)
	if err := err; err != nil {
		t.Fatalf("NoError: %v", err)
	}
	ctrlConn, err := hds.NewConn(c2, key, salt, true)
	if err := err; err != nil {
		t.Fatalf("NoError: %v", err)
	}

	ctrl := hds.NewSession(ctrlConn)

	// nil hapConn is fine — handleOpen/handleClose don't use it
	hs := newHKSVSession(srv, nil, accConn)

	return hs, ctrl, srv
}

// ====================================================================
// handleOpen
// ====================================================================

func TestSession_HandleOpen_CreatesConsumer(t *testing.T) {
	streams := newMockStreamProvider()
	hs, ctrl, srv := newTestHKSVSession(t, streams)

	// Drain controller side messages
	go func() {
		for {
			if _, err := ctrl.ReadMessage(); err != nil {
				return
			}
		}
	}()

	err := hs.handleOpen(1)
	if err := err; err != nil {
		t.Fatalf("NoError: %v", err)
	}

	// Consumer should be created and added to stream
	hs.mu.Lock()
	consumer := hs.consumer
	hs.mu.Unlock()
	if consumer == nil {
		t.Fatalf("NotNil:  consumer")
	}

	// Consumer should be added to stream provider
	if want, got := 1, streams.count("test-camera"); !reflect.DeepEqual(got, want) {
		t.Fatalf("Equal: got %#v, want %#v", got, want)
	}

	// Consumer should be tracked in server connections
	srv.mu.Lock()
	if !slices.Contains(srv.conns, any(consumer)) {
		t.Fatalf("Contains:  srv.conns, consumer")
	}
	srv.mu.Unlock()
}

func TestSession_HandleOpen_UsesPreparedConsumer(t *testing.T) {
	streams := newMockStreamProvider()
	hs, ctrl, srv := newTestHKSVSession(t, streams)

	// Pre-prepare a consumer
	prepared := NewHKSVConsumer(zerolog.Nop(), "test")
	prepared.initData = []byte("fake-init")
	close(prepared.initDone)
	srv.preparedConsumer = prepared

	// Drain controller side
	go func() {
		for {
			if _, err := ctrl.ReadMessage(); err != nil {
				return
			}
		}
	}()

	err := hs.handleOpen(1)
	if err := err; err != nil {
		t.Fatalf("NoError: %v", err)
	}

	// Should use the prepared consumer
	hs.mu.Lock()
	consumer := hs.consumer
	hs.mu.Unlock()
	if want, got := prepared, consumer; !reflect.DeepEqual(got, want) {
		t.Fatalf("Equal: got %#v, want %#v", got, want)
	}

	// preparedConsumer should be cleared
	if srv.takePreparedConsumer() != nil {
		t.Fatalf("Nil:  srv.takePreparedConsumer()")
	}
}

func TestSession_HandleOpen_StreamError(t *testing.T) {
	streams := newMockStreamProvider()
	streams.addErr = errors.New("stream offline")
	hs, _, _ := newTestHKSVSession(t, streams)

	err := hs.handleOpen(1)
	if err := err; err != nil {
		t.Fatalf("NoError: %v", err)
	} // handleOpen returns nil even on error

	hs.mu.Lock()
	if hs.consumer != nil {
		t.Fatalf("Nil:  hs.consumer, \"consumer should not be set on stream error\"")
	}
	hs.mu.Unlock()
}

func TestSession_HandleOpen_ReplacesExistingConsumer(t *testing.T) {
	streams := newMockStreamProvider()
	hs, ctrl, _ := newTestHKSVSession(t, streams)

	// Drain controller side
	go func() {
		for {
			if _, err := ctrl.ReadMessage(); err != nil {
				return
			}
		}
	}()

	// First open
	_ = hs.handleOpen(1)
	hs.mu.Lock()
	first := hs.consumer
	hs.mu.Unlock()
	if first == nil {
		t.Fatalf("NotNil:  first")
	}

	// Second open should stop the first consumer
	_ = hs.handleOpen(2)
	hs.mu.Lock()
	second := hs.consumer
	hs.mu.Unlock()
	if second == nil {
		t.Fatalf("NotNil:  second")
	}
	if want, got := first, second; reflect.DeepEqual(got, want) {
		t.Fatalf("NotEqual: got %#v, want %#v", got, want)
	}

	// First consumer should be stopped
	select {
	case <-first.Done():
		// OK
	default:
		t.Fatal("first consumer should be stopped when replaced")
	}
}

// ====================================================================
// handleClose
// ====================================================================

func TestSession_HandleClose_StopsRecording(t *testing.T) {
	streams := newMockStreamProvider()
	hs, ctrl, srv := newTestHKSVSession(t, streams)

	// Drain controller
	go func() {
		for {
			if _, err := ctrl.ReadMessage(); err != nil {
				return
			}
		}
	}()

	_ = hs.handleOpen(1)
	hs.mu.Lock()
	consumer := hs.consumer
	hs.mu.Unlock()
	if consumer == nil {
		t.Fatalf("NotNil:  consumer")
	}

	_ = hs.handleClose(1)

	// Consumer should be stopped and removed
	hs.mu.Lock()
	if hs.consumer != nil {
		t.Fatalf("Nil:  hs.consumer")
	}
	hs.mu.Unlock()

	select {
	case <-consumer.Done():
	default:
		t.Fatal("consumer should be stopped after handleClose")
	}

	if want, got := 0, streams.count("test-camera"); !reflect.DeepEqual(got, want) {
		t.Fatalf("Equal: got %#v, want %#v", got, want)
	}

	srv.mu.Lock()
	if slices.Contains(srv.conns, any(consumer)) {
		t.Fatalf("NotContains:  srv.conns, consumer")
	}
	srv.mu.Unlock()
}

func TestSession_HandleClose_NoConsumer(t *testing.T) {
	hs, _, _ := newTestHKSVSession(t, nil)
	// Should not panic when no consumer
	err := hs.handleClose(1)
	if err := err; err != nil {
		t.Fatalf("NoError: %v", err)
	}
}

// ====================================================================
// Close
// ====================================================================

func TestSession_Close_StopsActiveRecording(t *testing.T) {
	streams := newMockStreamProvider()
	hs, ctrl, _ := newTestHKSVSession(t, streams)

	go func() {
		for {
			if _, err := ctrl.ReadMessage(); err != nil {
				return
			}
		}
	}()

	_ = hs.handleOpen(1)
	hs.mu.Lock()
	consumer := hs.consumer
	hs.mu.Unlock()

	hs.Close()

	select {
	case <-consumer.Done():
	default:
		t.Fatal("Close should stop active consumer")
	}
}

func TestSession_Close_NoActiveRecording(t *testing.T) {
	hs, _, _ := newTestHKSVSession(t, nil)
	// Should not panic
	hs.Close()
}

// ====================================================================
// Full Session Lifecycle (integration)
// ====================================================================

func TestSession_FullLifecycle(t *testing.T) {
	// Simulates: open → stream → close → re-open → close

	streams := newMockStreamProvider()
	hs, ctrl, srv := newTestHKSVSession(t, streams)

	go func() {
		for {
			if _, err := ctrl.ReadMessage(); err != nil {
				return
			}
		}
	}()

	// First recording session
	_ = hs.handleOpen(1)
	hs.mu.Lock()
	c1 := hs.consumer
	hs.mu.Unlock()
	if c1 == nil {
		t.Fatalf("NotNil:  c1")
	}
	if want, got := 1, streams.count("test-camera"); !reflect.DeepEqual(got, want) {
		t.Fatalf("Equal: got %#v, want %#v", got, want)
	}

	// End first recording
	_ = hs.handleClose(1)
	if want, got := 0, streams.count("test-camera"); !reflect.DeepEqual(got, want) {
		t.Fatalf("Equal: got %#v, want %#v", got, want)
	}

	// Second recording session (re-open)
	_ = hs.handleOpen(2)
	hs.mu.Lock()
	c2 := hs.consumer
	hs.mu.Unlock()
	if c2 == nil {
		t.Fatalf("NotNil:  c2")
	}
	if want, got := c1, c2; reflect.DeepEqual(got, want) {
		t.Fatalf("NotEqual: got %#v, want %#v (%v)", got, want, "should be a new consumer")
	}
	if want, got := 1, streams.count("test-camera"); !reflect.DeepEqual(got, want) {
		t.Fatalf("Equal: got %#v, want %#v", got, want)
	}

	// Final close
	hs.Close()
	if want, got := 0, streams.count("test-camera"); !reflect.DeepEqual(got, want) {
		t.Fatalf("Equal: got %#v, want %#v", got, want)
	}

	// Verify server cleanup
	srv.mu.Lock()
	if len(srv.conns) != 0 {
		t.Fatalf("Empty:  srv.conns")
	}
	srv.mu.Unlock()
}

// ====================================================================
// stopRecording
// ====================================================================

func TestStopRecording_FullCleanup(t *testing.T) {
	streams := newMockStreamProvider()
	hs, ctrl, srv := newTestHKSVSession(t, streams)

	go func() {
		for {
			if _, err := ctrl.ReadMessage(); err != nil {
				return
			}
		}
	}()

	_ = hs.handleOpen(1)
	hs.mu.Lock()
	consumer := hs.consumer
	hs.mu.Unlock()

	// Verify consumer is tracked
	srv.mu.Lock()
	if !slices.Contains(srv.conns, any(consumer)) {
		t.Fatalf("Contains:  srv.conns, consumer")
	}
	srv.mu.Unlock()
	if want, got := 1, streams.count("test-camera"); !reflect.DeepEqual(got, want) {
		t.Fatalf("Equal: got %#v, want %#v", got, want)
	}

	// Stop recording
	hs.mu.Lock()
	hs.stopRecording()
	hs.mu.Unlock()

	// Verify full cleanup
	hs.mu.Lock()
	if hs.consumer != nil {
		t.Fatalf("Nil:  hs.consumer")
	}
	hs.mu.Unlock()

	select {
	case <-consumer.Done():
	default:
		t.Fatal("consumer should be stopped")
	}

	if want, got := 0, streams.count("test-camera"); !reflect.DeepEqual(got, want) {
		t.Fatalf("Equal: got %#v, want %#v", got, want)
	}

	srv.mu.Lock()
	if slices.Contains(srv.conns, any(consumer)) {
		t.Fatalf("NotContains:  srv.conns, consumer")
	}
	srv.mu.Unlock()
}

// ====================================================================
// Concurrent Session Operations
// ====================================================================

func TestSession_ConcurrentOpenClose(t *testing.T) {
	streams := newMockStreamProvider()
	hs, ctrl, _ := newTestHKSVSession(t, streams)

	go func() {
		for {
			if _, err := ctrl.ReadMessage(); err != nil {
				return
			}
		}
	}()

	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func(n int) {
			defer wg.Done()
			if n%2 == 0 {
				_ = hs.handleOpen(n)
			} else {
				_ = hs.handleClose(n)
			}
		}(i)
	}
	wg.Wait()

	// Clean close at the end
	hs.Close()

	// Verify no leaked consumers
	if !waitForCondition(func() bool {
		return streams.count("test-camera") == 0
	}, 2*time.Second, 50*time.Millisecond) {
		t.Fatal("condition did not become true before the deadline")
	}
}

// ====================================================================
// Server acceptHDS integration (partial)
// ====================================================================

func TestServer_AcceptHDS_Lifecycle(t *testing.T) {
	// Test the session stored in server is properly managed

	streams := newMockStreamProvider()
	srv := newTestServer(t, func(c *Config) {
		c.Streams = streams
	})

	key := []byte(core.RandString(16, 0))
	salt := core.RandString(32, 0)
	c1, c2 := net.Pipe()
	defer c2.Close()

	accConn, err := hds.NewConn(c1, key, salt, false)
	if err := err; err != nil {
		t.Fatalf("NoError: %v", err)
	}

	hs := newHKSVSession(srv, nil, accConn)

	srv.mu.Lock()
	srv.hksvSession = hs
	srv.mu.Unlock()

	// Verify session is set
	srv.mu.Lock()
	if srv.hksvSession == nil {
		t.Fatalf("NotNil:  srv.hksvSession")
	}
	srv.mu.Unlock()

	// Cleanup: session removal
	srv.mu.Lock()
	if srv.hksvSession == hs {
		srv.hksvSession = nil
	}
	srv.mu.Unlock()
	hs.Close()

	srv.mu.Lock()
	if srv.hksvSession != nil {
		t.Fatalf("Nil:  srv.hksvSession")
	}
	srv.mu.Unlock()
}

// ====================================================================
// prepareHKSVConsumer integration
// ====================================================================

func TestPrepareHKSVConsumer_OnlyWhenArmedAndNotDuplicated(t *testing.T) {
	streams := newMockStreamProvider()
	srv := newTestServer(t, func(c *Config) { c.Streams = streams })
	srv.prepareHKSVConsumer()
	if srv.preparedConsumer != nil {
		t.Fatalf("Nil:  srv.preparedConsumer")
	}

	srv.recordingActive = true
	srv.prepareHKSVConsumer()
	first := srv.preparedConsumer
	if first == nil {
		t.Fatalf("NotNil:  first")
	}
	if want, got := 4*time.Second, first.prebuffer; !reflect.DeepEqual(got, want) {
		t.Fatalf("Equal: got %#v, want %#v", got, want)
	}
	srv.prepareHKSVConsumer()
	if got, want := first, srv.preparedConsumer; got != want {
		t.Fatalf("Same: got %#v, want %#v", got, want)
	}
	if want, got := 1, streams.count(srv.stream); !reflect.DeepEqual(got, want) {
		t.Fatalf("Equal: got %#v, want %#v", got, want)
	}

	if got, want := first, srv.takePreparedConsumer(); got != want {
		t.Fatalf("Same: got %#v, want %#v", got, want)
	}
	if srv.preparedConsumer != nil {
		t.Fatalf("Nil:  srv.preparedConsumer")
	}
	streams.RemoveConsumer(srv.stream, first)
	_ = first.Stop()
}

func TestPrepareHKSVConsumer_StreamError(t *testing.T) {
	streams := newMockStreamProvider()
	streams.addErr = errors.New("no stream")
	srv := newTestServer(t, func(c *Config) { c.Streams = streams })
	srv.recordingActive = true
	srv.prepareHKSVConsumer()
	if srv.preparedConsumer != nil {
		t.Fatalf("Nil:  srv.preparedConsumer")
	}
}

func BenchmarkServer_AddDelConn(b *testing.B) {
	streams := newMockStreamProvider()
	srv, _ := NewServer(Config{
		StreamName: "bench",
		Pin:        "27041991",
		HKSV:       true,
		Streams:    streams,
		Logger:     zerolog.Nop(),
	})

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		conn := i
		srv.AddConn(conn)
		srv.DelConn(conn)
	}
}

func BenchmarkServer_AddDelPair(b *testing.B) {
	streams := newMockStreamProvider()
	srv, _ := NewServer(Config{
		StreamName: "bench",
		Pin:        "27041991",
		HKSV:       true,
		Streams:    streams,
		Logger:     zerolog.Nop(),
	})

	pub := []byte{1, 2, 3, 4}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		id := "unknown-connection"
		srv.AddPair(id, pub, hap.PermissionAdmin)
		srv.DelPair(id)
	}
}

func BenchmarkServer_SetMotionDetected(b *testing.B) {
	streams := newMockStreamProvider()
	srv, _ := NewServer(Config{
		StreamName: "bench",
		Pin:        "27041991",
		HKSV:       true,
		Streams:    streams,
		Logger:     zerolog.Nop(),
	})

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		srv.SetMotionDetected(i%2 == 0)
	}
}

func BenchmarkServer_MarshalJSON(b *testing.B) {
	streams := newMockStreamProvider()
	srv, _ := NewServer(Config{
		StreamName: "bench",
		Pin:        "27041991",
		HKSV:       true,
		Streams:    streams,
		Logger:     zerolog.Nop(),
	})

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, _ = srv.MarshalJSON()
	}
}
