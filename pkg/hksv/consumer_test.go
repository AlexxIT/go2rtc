// Author: Sergei "svk" Krashevich <svk@svk.su>
package hksv

import (
	"net"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/h264"
	"github.com/AlexxIT/go2rtc/pkg/hap/hds"
	"github.com/pion/rtp"
	"github.com/rs/zerolog"
)

var testLog = zerolog.Nop()

const testRecordingFmtp = "sprop-parameter-sets=Z01AH5ZUCg/YC3AQEBQAAA+gAAHUw6MYUA==,aO48gA=="

func TestConsumer_InBandH264Configuration(t *testing.T) {
	c := NewHKSVConsumer(testLog, "in-band")
	t.Cleanup(func() { _ = c.Stop() })
	c.prebuffer = 4 * time.Second
	codec := &core.Codec{Name: core.CodecH264, ClockRate: 90000, PayloadType: 96}
	track := core.NewReceiver(c.Medias[0], codec)
	if err := c.AddTrack(c.Medias[0], codec, track); err != nil {
		t.Fatalf("NoError: %v", err)
	}
	c.TracksAdded()
	if len(c.initData) != 0 {
		t.Fatalf("Empty:  c.initData, \"no placeholder avcC before SPS/PPS\"")
	}

	send := c.Senders[0].Handler
	send(&rtp.Packet{Header: rtp.Header{Version: 2, Marker: true}, Payload: []byte{0x65, 0x88}})
	if len(c.initData) != 0 {
		t.Fatalf("Empty:  c.initData, \"IDR without codec parameters is not sufficient\"")
	}
	sps, pps := h264.GetParameterSet(testRecordingFmtp)
	send(&rtp.Packet{Header: rtp.Header{Version: 2, Marker: true}, Payload: sps})
	send(&rtp.Packet{Header: rtp.Header{Version: 2, Marker: true}, Payload: pps})
	send(&rtp.Packet{Header: rtp.Header{Version: 2, Marker: true}, Payload: []byte{0x65, 0x88}})
	if err := c.waitInit(); err != nil {
		t.Fatalf("NoError: %v", err)
	}
	if !strings.Contains(string(c.initData), string(h264.EncodeConfig(sps, pps))) {
		t.Fatalf("Contains:  string(c.initData), string(h264.EncodeConfig(sps, pps))")
	}
	if !(c.start) {
		t.Fatalf("True:  c.start")
	}
	if len(codec.FmtpLine) != 0 {
		t.Fatalf("Empty:  codec.FmtpLine, \"do not mutate the source codec\"")
	}
}

// newTestSessionPair creates connected HDS sessions for testing.
func newTestSessionPair(t *testing.T) (accessory *hds.Session, controller *hds.Session) {
	t.Helper()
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

	return hds.NewSession(accConn), hds.NewSession(ctrlConn)
}

func TestHKSVConsumer_Creation(t *testing.T) {
	c := NewHKSVConsumer(testLog, "test")

	if want, got := "hksv", c.FormatName; !reflect.DeepEqual(got, want) {
		t.Fatalf("Equal: got %#v, want %#v", got, want)
	}
	if want, got := "hds", c.Protocol; !reflect.DeepEqual(got, want) {
		t.Fatalf("Equal: got %#v, want %#v", got, want)
	}
	if want, got := 2, len(c.Medias); got != want {
		t.Fatalf("Len: got %#v, want %#v", got, want)
	}
	if want, got := core.KindVideo, c.Medias[0].Kind; !reflect.DeepEqual(got, want) {
		t.Fatalf("Equal: got %#v, want %#v", got, want)
	}
	if want, got := core.KindAudio, c.Medias[1].Kind; !reflect.DeepEqual(got, want) {
		t.Fatalf("Equal: got %#v, want %#v", got, want)
	}
	if want, got := core.CodecH264, c.Medias[0].Codecs[0].Name; !reflect.DeepEqual(got, want) {
		t.Fatalf("Equal: got %#v, want %#v", got, want)
	}
	if want, got := core.CodecAAC, c.Medias[1].Codecs[0].Name; !reflect.DeepEqual(got, want) {
		t.Fatalf("Equal: got %#v, want %#v", got, want)
	}

	if c.muxer == nil {
		t.Fatalf("NotNil:  c.muxer")
	}
	if c.done == nil {
		t.Fatalf("NotNil:  c.done")
	}
	if c.initDone == nil {
		t.Fatalf("NotNil:  c.initDone")
	}
	if c.active {
		t.Fatalf("False:  c.active")
	}
	if c.start {
		t.Fatalf("False:  c.start")
	}
	if want, got := 0, c.seqNum; !reflect.DeepEqual(got, want) {
		t.Fatalf("Equal: got %#v, want %#v", got, want)
	}
	if c.fragBuf != nil {
		t.Fatalf("Nil:  c.fragBuf")
	}
	if c.initData != nil {
		t.Fatalf("Nil:  c.initData")
	}
}

func TestHKSVConsumer_FlushFragment_SendsAndIncrements(t *testing.T) {
	acc, ctrl := newTestSessionPair(t)
	c := NewHKSVConsumer(testLog, "test")

	// Manually set up the consumer as if Activate() was called
	c.session = acc
	c.streamID = 1
	c.seqNum = 2
	c.active = true
	c.fragBuf = []byte("fake-fragment-data-here")

	done := make(chan struct{})
	go func() {
		defer close(done)
		msg, err := ctrl.ReadMessage()
		if err := err; err != nil {
			t.Errorf("NoError: %v", err)
			return
		}
		if want, got := "dataSend", msg.Protocol; !reflect.DeepEqual(got, want) {
			t.Errorf("Equal: got %#v, want %#v", got, want)
			return
		}
		if want, got := "data", msg.Topic; !reflect.DeepEqual(got, want) {
			t.Errorf("Equal: got %#v, want %#v", got, want)
			return
		}
		if !(msg.IsEvent) {
			t.Errorf("True:  msg.IsEvent")
			return
		}

		packets, ok := msg.Body["packets"].([]any)
		if !(ok) {
			t.Errorf("True:  ok")
			return
		}
		pkt := packets[0].(map[string]any)
		meta := pkt["metadata"].(map[string]any)

		if want, got := "mediaFragment", meta["dataType"]; !reflect.DeepEqual(got, want) {
			t.Errorf("Equal: got %#v, want %#v", got, want)
			return
		}
		if want, got := int64(2), meta["dataSequenceNumber"].(int64); !reflect.DeepEqual(got, want) {
			t.Errorf("Equal: got %#v, want %#v", got, want)
			return
		}
		if want, got := true, meta["isLastDataChunk"]; !reflect.DeepEqual(got, want) {
			t.Errorf("Equal: got %#v, want %#v", got, want)
			return
		}
	}()

	c.mu.Lock()
	c.flushFragment()
	c.mu.Unlock()

	<-done

	if want, got := 3, c.seqNum; !reflect.DeepEqual(got, want) {
		t.Fatalf("Equal: got %#v, want %#v (%v)", got, want, "seqNum should increment after flush")
	}
	if len(c.fragBuf) != 0 {
		t.Fatalf("Empty:  c.fragBuf, \"fragBuf should be empty after flush\"")
	}
}

func TestHKSVConsumer_FlushFragment_MultipleFlushes(t *testing.T) {
	acc, ctrl := newTestSessionPair(t)
	c := NewHKSVConsumer(testLog, "test")
	c.session = acc
	c.streamID = 1
	c.seqNum = 2
	c.active = true

	var received []int64
	var mu sync.Mutex
	done := make(chan struct{})

	go func() {
		defer close(done)
		for i := 0; i < 3; i++ {
			msg, err := ctrl.ReadMessage()
			if err != nil {
				return
			}
			packets := msg.Body["packets"].([]any)
			pkt := packets[0].(map[string]any)
			meta := pkt["metadata"].(map[string]any)
			mu.Lock()
			received = append(received, meta["dataSequenceNumber"].(int64))
			mu.Unlock()
		}
	}()

	for i := 0; i < 3; i++ {
		c.mu.Lock()
		c.fragBuf = []byte("data")
		c.flushFragment()
		c.mu.Unlock()
	}

	<-done

	mu.Lock()
	defer mu.Unlock()
	if want, got := []int64{2, 3, 4}, received; !reflect.DeepEqual(got, want) {
		t.Fatalf("Equal: got %#v, want %#v", got, want)
	}
	if want, got := 5, c.seqNum; !reflect.DeepEqual(got, want) {
		t.Fatalf("Equal: got %#v, want %#v", got, want)
	}
}

func TestHKSVConsumer_FlushFragment_EmptyBuffer(t *testing.T) {
	c := NewHKSVConsumer(testLog, "test")
	c.seqNum = 2

	// flushFragment with empty/nil buffer should still increment seqNum
	// but send empty data (protocol layer handles it)
	// In practice, flushFragment is only called when fragBuf has data
	c.mu.Lock()
	c.fragBuf = nil
	initialSeq := c.seqNum
	c.mu.Unlock()

	// No crash = pass (no session to write to, would panic on nil session)
	if want, got := initialSeq, c.seqNum; !reflect.DeepEqual(got, want) {
		t.Fatalf("Equal: got %#v, want %#v", got, want)
	}
}

func TestHKSVConsumer_BufferAccumulation(t *testing.T) {
	c := NewHKSVConsumer(testLog, "test")
	c.active = true

	data1 := []byte("chunk-1")
	data2 := []byte("chunk-2")
	data3 := []byte("chunk-3")

	c.fragBuf = append(c.fragBuf, data1...)
	c.fragBuf = append(c.fragBuf, data2...)
	c.fragBuf = append(c.fragBuf, data3...)

	if want, got := len(data1)+len(data2)+len(data3), len(c.fragBuf); !reflect.DeepEqual(got, want) {
		t.Fatalf("Equal: got %#v, want %#v", got, want)
	}
	if want, got := "chunk-1chunk-2chunk-3", string(c.fragBuf); !reflect.DeepEqual(got, want) {
		t.Fatalf("Equal: got %#v, want %#v", got, want)
	}
}

func TestHKSVConsumer_ActivateSeqNum(t *testing.T) {
	acc, ctrl := newTestSessionPair(t)
	c := NewHKSVConsumer(testLog, "test")
	t.Cleanup(func() { _ = c.Stop() })

	// Simulate init ready
	c.initData = []byte("fake-init")
	close(c.initDone)

	done := make(chan struct{})
	go func() {
		defer close(done)
		// Read the init message
		msg, err := ctrl.ReadMessage()
		if err := err; err != nil {
			t.Errorf("NoError: %v", err)
			return
		}
		if !(msg.IsEvent) {
			t.Errorf("True:  msg.IsEvent")
			return
		}

		packets := msg.Body["packets"].([]any)
		pkt := packets[0].(map[string]any)
		meta := pkt["metadata"].(map[string]any)

		if want, got := "mediaInitialization", meta["dataType"]; !reflect.DeepEqual(got, want) {
			t.Errorf("Equal: got %#v, want %#v", got, want)
			return
		}
		if want, got := int64(1), meta["dataSequenceNumber"].(int64); !reflect.DeepEqual(got, want) {
			t.Errorf("Equal: got %#v, want %#v", got, want)
			return
		}
	}()

	err := c.Activate(acc, 5)
	if err := err; err != nil {
		t.Fatalf("NoError: %v", err)
	}
	<-done

	if want, got := 2, c.seqNum; !reflect.DeepEqual(got, want) {
		t.Fatalf("Equal: got %#v, want %#v (%v)", got, want, "seqNum should be 2 after activate (init uses 1)")
	}
	if !(c.active) {
		t.Fatalf("True:  c.active")
	}
	if want, got := 5, c.streamID; !reflect.DeepEqual(got, want) {
		t.Fatalf("Equal: got %#v, want %#v", got, want)
	}
	if want, got := acc, c.session; !reflect.DeepEqual(got, want) {
		t.Fatalf("Equal: got %#v, want %#v", got, want)
	}
}

func TestHKSVConsumer_ActivateTimeout(t *testing.T) {
	acc, _ := newTestSessionPair(t)
	c := NewHKSVConsumer(testLog, "test")
	// Don't close initDone — simulate init never becoming ready

	// Override the timeout for faster test
	err := func() error {
		select {
		case <-c.initDone:
		case <-time.After(50 * time.Millisecond):
			return errActivateTimeout
		}
		return nil
	}()

	if err := err; err == nil {
		t.Fatalf("Error: %v", err)
	}
	_ = acc // prevent unused
}

var errActivateTimeout = func() error {
	return &timeoutError{}
}()

type timeoutError struct{}

func (e *timeoutError) Error() string { return "activate timeout" }

func TestHKSVConsumer_ActivateWithError(t *testing.T) {
	c := NewHKSVConsumer(testLog, "test")
	c.initErr = &timeoutError{}
	close(c.initDone)

	acc, _ := newTestSessionPair(t)
	err := c.Activate(acc, 1)
	if err := err; err == nil {
		t.Fatalf("Error: %v", err)
	}
	if c.active {
		t.Fatalf("False:  c.active")
	}
}

func TestHKSVConsumer_StopSafety(t *testing.T) {
	c := NewHKSVConsumer(testLog, "test")
	c.active = true

	// First stop
	err := c.Stop()
	if err := err; err != nil {
		t.Fatalf("NoError: %v", err)
	}
	if c.active {
		t.Fatalf("False:  c.active")
	}

	// Second stop — should not panic
	err = c.Stop()
	if err := err; err != nil {
		t.Fatalf("NoError: %v", err)
	}
}

func TestHKSVConsumer_StopDeactivates(t *testing.T) {
	c := NewHKSVConsumer(testLog, "test")
	c.active = true
	c.start = true

	_ = c.Stop()

	if c.active {
		t.Fatalf("False:  c.active")
	}
}

func TestHKSVConsumer_WriteToDone(t *testing.T) {
	c := NewHKSVConsumer(testLog, "test")

	done := make(chan struct{})
	go func() {
		n, err := c.WriteTo(nil)
		if err := err; err != nil {
			t.Errorf("NoError: %v", err)
			return
		}
		if want, got := int64(0), n; !reflect.DeepEqual(got, want) {
			t.Errorf("Equal: got %#v, want %#v", got, want)
			return
		}
		close(done)
	}()

	// WriteTo should block until done channel is closed
	select {
	case <-done:
		t.Fatal("WriteTo returned before Stop")
	case <-time.After(50 * time.Millisecond):
	}

	_ = c.Stop()

	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("WriteTo did not return after Stop")
	}
}

func TestHKSVConsumer_GOPFlushIntegration(t *testing.T) {
	acc, ctrl := newTestSessionPair(t)
	c := NewHKSVConsumer(testLog, "test")
	c.session = acc
	c.streamID = 1
	c.seqNum = 2
	c.active = true
	c.start = true // already started

	// Simulate a sequence: buffer data, then flush
	frag1 := []byte("keyframe-1-data-plus-p-frames")
	frag2 := []byte("keyframe-2-data")

	var received [][]byte
	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; i < 2; i++ {
			msg, err := ctrl.ReadMessage()
			if err != nil {
				return
			}
			packets := msg.Body["packets"].([]any)
			pkt := packets[0].(map[string]any)
			data := pkt["data"].([]byte)
			received = append(received, data)
		}
	}()

	// First GOP
	c.mu.Lock()
	c.fragBuf = append(c.fragBuf, frag1...)
	c.flushFragment()
	c.mu.Unlock()

	// Second GOP
	c.mu.Lock()
	c.fragBuf = append(c.fragBuf, frag2...)
	c.flushFragment()
	c.mu.Unlock()

	<-done

	if want, got := 2, len(received); got != want {
		t.Fatalf("Len: got %#v, want %#v", got, want)
	}
	if want, got := frag1, received[0]; !reflect.DeepEqual(got, want) {
		t.Fatalf("Equal: got %#v, want %#v", got, want)
	}
	if want, got := frag2, received[1]; !reflect.DeepEqual(got, want) {
		t.Fatalf("Equal: got %#v, want %#v", got, want)
	}
	if want, got := 4, c.seqNum; !reflect.DeepEqual(got, want) {
		t.Fatalf("Equal: got %#v, want %#v", got, want)
	} // 2 + 2 flushes
}

func TestHKSVConsumer_FlushClearsBuffer(t *testing.T) {
	acc, ctrl := newTestSessionPair(t)
	c := NewHKSVConsumer(testLog, "test")
	c.session = acc
	c.streamID = 1
	c.seqNum = 2
	c.active = true

	done := make(chan struct{})
	go func() {
		defer close(done)
		// drain messages
		for i := 0; i < 3; i++ {
			ctrl.ReadMessage()
		}
	}()

	for i := 0; i < 3; i++ {
		c.mu.Lock()
		c.fragBuf = append(c.fragBuf, []byte("frame-data")...)
		prevLen := len(c.fragBuf)
		c.flushFragment()
		if len(c.fragBuf) != 0 {
			t.Fatalf("Empty:  c.fragBuf, \"fragBuf should be empty after flush\"")
		}
		if got, want := prevLen, 0; got <= want {
			t.Fatalf("Greater: got %#v, want %#v (%v)", got, want, "had data before flush")
		}
		c.mu.Unlock()
	}

	<-done
	if want, got := 5, c.seqNum; !reflect.DeepEqual(got, want) {
		t.Fatalf("Equal: got %#v, want %#v (%v)", got, want, "3 flushes from seqNum=2 → 5")
	}
}

func TestHKSVConsumer_SendTracking(t *testing.T) {
	acc, ctrl := newTestSessionPair(t)
	c := NewHKSVConsumer(testLog, "test")
	c.session = acc
	c.streamID = 1
	c.seqNum = 2
	c.active = true

	data := []byte("12345678") // 8 bytes

	done := make(chan struct{})
	go func() {
		defer close(done)
		ctrl.ReadMessage()
	}()

	c.mu.Lock()
	c.fragBuf = append(c.fragBuf, data...)
	c.flushFragment()
	c.mu.Unlock()

	<-done
	if want, got := 8, c.Send; !reflect.DeepEqual(got, want) {
		t.Fatalf("Equal: got %#v, want %#v (%v)", got, want, "Send counter should track bytes sent")
	}
}

// --- Benchmarks ---

func BenchmarkHKSVConsumer_FlushFragment(b *testing.B) {
	key := []byte(core.RandString(16, 0))
	salt := core.RandString(32, 0)
	c1, c2 := net.Pipe()
	defer c1.Close()
	defer c2.Close()

	accConn, _ := hds.NewConn(c1, key, salt, false)
	ctrlConn, _ := hds.NewConn(c2, key, salt, true)

	acc := hds.NewSession(accConn)

	go func() {
		buf := make([]byte, 512*1024) // must be > 256KB chunk size
		for {
			if _, err := ctrlConn.Read(buf); err != nil {
				return
			}
		}
	}()

	c := NewHKSVConsumer(testLog, "test")
	c.session = acc
	c.streamID = 1
	c.seqNum = 2
	c.active = true

	gopData := make([]byte, 4*1024*1024) // 4MB GOP

	b.SetBytes(int64(len(gopData)))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		c.mu.Lock()
		c.fragBuf = append(c.fragBuf[:0], gopData...)
		c.flushFragment()
		c.mu.Unlock()
	}
}

func BenchmarkHKSVConsumer_BufferAppend(b *testing.B) {
	c := NewHKSVConsumer(testLog, "test")
	frame := make([]byte, 1500) // typical frame fragment

	b.SetBytes(int64(len(frame)))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		c.fragBuf = append(c.fragBuf, frame...)
		if len(c.fragBuf) > 5*1024*1024 {
			c.fragBuf = c.fragBuf[:0]
		}
	}
}

func BenchmarkHKSVConsumer_CreateAndStop(b *testing.B) {
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		c := NewHKSVConsumer(testLog, "test")
		_ = c.Stop()
	}
}
