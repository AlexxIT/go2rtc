package hds

import (
	"bytes"
	"net"
	"reflect"
	"testing"

	"github.com/AlexxIT/go2rtc/pkg/core"
)

// newSessionPair creates a connected accessory/controller session pair for testing.
func newSessionPair(t *testing.T) (accessory *Session, controller *Session) {
	t.Helper()
	key := []byte(core.RandString(16, 0))
	salt := core.RandString(32, 0)

	c1, c2 := net.Pipe()
	t.Cleanup(func() { c1.Close(); c2.Close() })

	accConn, err := NewConn(c1, key, salt, false) // accessory
	if err := err; err != nil {
		t.Fatalf("NoError: %v", err)
	}
	ctrlConn, err := NewConn(c2, key, salt, true) // controller
	if err := err; err != nil {
		t.Fatalf("NoError: %v", err)
	}

	return NewSession(accConn), NewSession(ctrlConn)
}

// readLargeMsg reads a message using a large buffer (for messages with 256KB+ chunks).
// Session.ReadMessage uses 64KB which is too small for media chunks in tests.
func readLargeMsg(t *testing.T, s *Session) *Message {
	t.Helper()
	buf := make([]byte, 512*1024) // 512KB
	n, err := s.conn.Read(buf)
	if err := err; err != nil {
		t.Fatalf("NoError: %v", err)
	}
	data := buf[:n]

	if got, want := len(data), 2; got < want {
		t.Fatalf("GreaterOrEqual: got %#v, want %#v", got, want)
	}
	headerLen := int(data[0])
	if got, want := len(data), 1+headerLen; got < want {
		t.Fatalf("GreaterOrEqual: got %#v, want %#v", got, want)
	}

	headerVal, err := OpackUnmarshal(data[1 : 1+headerLen])
	if err := err; err != nil {
		t.Fatalf("NoError: %v", err)
	}
	header := headerVal.(map[string]any)

	msg := &Message{Protocol: opackString(header["protocol"])}
	if topic, ok := header["event"]; ok {
		msg.IsEvent = true
		msg.Topic = opackString(topic)
	} else if topic, ok := header["response"]; ok {
		msg.Topic = opackString(topic)
		msg.ID = opackInt(header["id"])
		msg.Status = opackInt(header["status"])
	} else if topic, ok := header["request"]; ok {
		msg.Topic = opackString(topic)
		msg.ID = opackInt(header["id"])
	}

	bodyData := data[1+headerLen:]
	if len(bodyData) > 0 {
		bodyVal, err := OpackUnmarshal(bodyData)
		if err := err; err != nil {
			t.Fatalf("NoError: %v", err)
		}
		if m, ok := bodyVal.(map[string]any); ok {
			msg.Body = m
		}
	}
	return msg
}

// extractPacket extracts data and metadata from a dataSend.data message body.
func extractPacket(t *testing.T, body map[string]any) (data []byte, metadata map[string]any) {
	t.Helper()
	packets, ok := body["packets"].([]any)
	if !(ok) {
		t.Fatalf("True:  ok, \"packets must be array\"")
	}
	if want, got := 1, len(packets); got != want {
		t.Fatalf("Len: got %#v, want %#v", got, want)
	}

	pkt, ok := packets[0].(map[string]any)
	if !(ok) {
		t.Fatalf("True:  ok, \"packet element must be dict\"")
	}

	data, ok = pkt["data"].([]byte)
	if !(ok) {
		t.Fatalf("True:  ok, \"data must be []byte\"")
	}

	metadata, ok = pkt["metadata"].(map[string]any)
	if !(ok) {
		t.Fatalf("True:  ok, \"metadata must be dict\"")
	}
	return
}

// --- SendMediaInit tests ---

func TestSendMediaInit_Structure(t *testing.T) {
	acc, ctrl := newSessionPair(t)

	initData := bytes.Repeat([]byte{0xAB}, 100)

	go func() {
		if err := acc.SendMediaInit(1, initData); err != nil {
			t.Errorf("NoError: %v", err)
			return
		}
	}()

	msg, err := ctrl.ReadMessage()
	if err := err; err != nil {
		t.Fatalf("NoError: %v", err)
	}

	if want, got := ProtoDataSend, msg.Protocol; !reflect.DeepEqual(got, want) {
		t.Fatalf("Equal: got %#v, want %#v", got, want)
	}
	if want, got := TopicData, msg.Topic; !reflect.DeepEqual(got, want) {
		t.Fatalf("Equal: got %#v, want %#v", got, want)
	}
	if !(msg.IsEvent) {
		t.Fatalf("True:  msg.IsEvent")
	}
	if want, got := int64(1), opackInt(msg.Body["streamId"]); !reflect.DeepEqual(got, want) {
		t.Fatalf("Equal: got %#v, want %#v", got, want)
	}

	data, meta := extractPacket(t, msg.Body)
	if want, got := initData, data; !reflect.DeepEqual(got, want) {
		t.Fatalf("Equal: got %#v, want %#v", got, want)
	}
	if want, got := "mediaInitialization", opackString(meta["dataType"]); !reflect.DeepEqual(got, want) {
		t.Fatalf("Equal: got %#v, want %#v", got, want)
	}
	if want, got := int64(1), opackInt(meta["dataSequenceNumber"]); !reflect.DeepEqual(got, want) {
		t.Fatalf("Equal: got %#v, want %#v", got, want)
	}
	if want, got := int64(1), opackInt(meta["dataChunkSequenceNumber"]); !reflect.DeepEqual(got, want) {
		t.Fatalf("Equal: got %#v, want %#v", got, want)
	}
	if want, got := true, meta["isLastDataChunk"]; !reflect.DeepEqual(got, want) {
		t.Fatalf("Equal: got %#v, want %#v", got, want)
	}
	if want, got := int64(len(initData)), opackInt(meta["dataTotalSize"]); !reflect.DeepEqual(got, want) {
		t.Fatalf("Equal: got %#v, want %#v", got, want)
	}
}

func TestSendMediaInit_AlwaysSeqOne(t *testing.T) {
	acc, ctrl := newSessionPair(t)

	go func() {
		if err := acc.SendMediaInit(42, []byte{1, 2, 3}); err != nil {
			t.Errorf("NoError: %v", err)
			return
		}
	}()

	msg, err := ctrl.ReadMessage()
	if err := err; err != nil {
		t.Fatalf("NoError: %v", err)
	}

	_, meta := extractPacket(t, msg.Body)
	if want, got := int64(1), opackInt(meta["dataSequenceNumber"]); !reflect.DeepEqual(got, want) {
		t.Fatalf("Equal: got %#v, want %#v", got, want)
	}
	if want, got := int64(42), opackInt(msg.Body["streamId"]); !reflect.DeepEqual(got, want) {
		t.Fatalf("Equal: got %#v, want %#v", got, want)
	}
}

// --- SendMediaFragment single chunk tests ---

func TestSendMediaFragment_SingleChunk(t *testing.T) {
	acc, ctrl := newSessionPair(t)

	fragment := bytes.Repeat([]byte{0xCD}, 1000) // well under 256KB

	go func() {
		if err := acc.SendMediaFragment(5, fragment, 3); err != nil {
			t.Errorf("NoError: %v", err)
			return
		}
	}()

	msg, err := ctrl.ReadMessage()
	if err := err; err != nil {
		t.Fatalf("NoError: %v", err)
	}

	data, meta := extractPacket(t, msg.Body)
	if want, got := fragment, data; !reflect.DeepEqual(got, want) {
		t.Fatalf("Equal: got %#v, want %#v", got, want)
	}
	if want, got := "mediaFragment", opackString(meta["dataType"]); !reflect.DeepEqual(got, want) {
		t.Fatalf("Equal: got %#v, want %#v", got, want)
	}
	if want, got := int64(3), opackInt(meta["dataSequenceNumber"]); !reflect.DeepEqual(got, want) {
		t.Fatalf("Equal: got %#v, want %#v", got, want)
	}
	if want, got := int64(1), opackInt(meta["dataChunkSequenceNumber"]); !reflect.DeepEqual(got, want) {
		t.Fatalf("Equal: got %#v, want %#v", got, want)
	}
	if want, got := true, meta["isLastDataChunk"]; !reflect.DeepEqual(got, want) {
		t.Fatalf("Equal: got %#v, want %#v", got, want)
	}
	if want, got := int64(1000), opackInt(meta["dataTotalSize"]); !reflect.DeepEqual(got, want) {
		t.Fatalf("Equal: got %#v, want %#v", got, want)
	}
}

// --- SendMediaFragment multi-chunk tests (using readLargeMsg) ---

func TestSendFinalMediaFragmentMarksOnlyLastChunk(t *testing.T) {
	acc, ctrl := newSessionPair(t)
	result := make(chan error, 1)
	go func() {
		result <- acc.SendFinalMediaFragment(1, make([]byte, maxChunkSize+16), 7)
	}()
	first := readLargeMsg(t, ctrl)
	_, marked := first.Body["endOfStream"]
	if marked {
		t.Fatalf("False:  marked")
	}
	last := readLargeMsg(t, ctrl)
	if want, got := true, last.Body["endOfStream"]; !reflect.DeepEqual(got, want) {
		t.Fatalf("Equal: got %#v, want %#v", got, want)
	}
	_, meta := extractPacket(t, last.Body)
	if want, got := true, meta["isLastDataChunk"]; !reflect.DeepEqual(got, want) {
		t.Fatalf("Equal: got %#v, want %#v", got, want)
	}
	if want, got := int64(7), opackInt(meta["dataSequenceNumber"]); !reflect.DeepEqual(got, want) {
		t.Fatalf("Equal: got %#v, want %#v", got, want)
	}
	if err := <-result; err != nil {
		t.Fatalf("NoError: %v", err)
	}
}

func TestSendMediaFragment_MultipleChunks(t *testing.T) {
	acc, ctrl := newSessionPair(t)

	totalSize := maxChunkSize*2 + 100 // 2 full chunks + partial
	fragment := make([]byte, totalSize)
	for i := range fragment {
		fragment[i] = byte(i % 251) // use prime to verify no data corruption
	}

	go func() {
		if err := acc.SendMediaFragment(1, fragment, 7); err != nil {
			t.Errorf("NoError: %v", err)
			return
		}
	}()

	var assembled []byte

	// Chunk 1: full 256KB
	msg1 := readLargeMsg(t, ctrl)
	data1, meta1 := extractPacket(t, msg1.Body)
	if want, got := maxChunkSize, len(data1); got != want {
		t.Fatalf("Len: got %#v, want %#v", got, want)
	}
	if want, got := int64(1), opackInt(meta1["dataChunkSequenceNumber"]); !reflect.DeepEqual(got, want) {
		t.Fatalf("Equal: got %#v, want %#v", got, want)
	}
	if want, got := false, meta1["isLastDataChunk"]; !reflect.DeepEqual(got, want) {
		t.Fatalf("Equal: got %#v, want %#v", got, want)
	}
	if want, got := int64(totalSize), opackInt(meta1["dataTotalSize"]); !reflect.DeepEqual(got, want) {
		t.Fatalf("Equal: got %#v, want %#v", got, want)
	}
	if want, got := int64(7), opackInt(meta1["dataSequenceNumber"]); !reflect.DeepEqual(got, want) {
		t.Fatalf("Equal: got %#v, want %#v", got, want)
	}
	assembled = append(assembled, data1...)

	// Chunk 2: full 256KB
	msg2 := readLargeMsg(t, ctrl)
	data2, meta2 := extractPacket(t, msg2.Body)
	if want, got := maxChunkSize, len(data2); got != want {
		t.Fatalf("Len: got %#v, want %#v", got, want)
	}
	if want, got := int64(2), opackInt(meta2["dataChunkSequenceNumber"]); !reflect.DeepEqual(got, want) {
		t.Fatalf("Equal: got %#v, want %#v", got, want)
	}
	if want, got := false, meta2["isLastDataChunk"]; !reflect.DeepEqual(got, want) {
		t.Fatalf("Equal: got %#v, want %#v", got, want)
	}
	// dataTotalSize only in first chunk
	_, hasTotalSize := meta2["dataTotalSize"]
	if hasTotalSize {
		t.Fatalf("False:  hasTotalSize, \"dataTotalSize should only be in first chunk\"")
	}
	assembled = append(assembled, data2...)

	// Chunk 3: remaining 100 bytes
	msg3 := readLargeMsg(t, ctrl)
	data3, meta3 := extractPacket(t, msg3.Body)
	if want, got := 100, len(data3); got != want {
		t.Fatalf("Len: got %#v, want %#v", got, want)
	}
	if want, got := int64(3), opackInt(meta3["dataChunkSequenceNumber"]); !reflect.DeepEqual(got, want) {
		t.Fatalf("Equal: got %#v, want %#v", got, want)
	}
	if want, got := true, meta3["isLastDataChunk"]; !reflect.DeepEqual(got, want) {
		t.Fatalf("Equal: got %#v, want %#v", got, want)
	}
	assembled = append(assembled, data3...)

	if want, got := fragment, assembled; !reflect.DeepEqual(got, want) {
		t.Fatalf("Equal: got %#v, want %#v (%v)", got, want, "reassembled data must match original")
	}
}

func TestSendMediaFragment_ExactChunkBoundary(t *testing.T) {
	acc, ctrl := newSessionPair(t)

	fragment := bytes.Repeat([]byte{0xAA}, maxChunkSize) // exactly 256KB

	go func() {
		if err := acc.SendMediaFragment(1, fragment, 2); err != nil {
			t.Errorf("NoError: %v", err)
			return
		}
	}()

	msg := readLargeMsg(t, ctrl)
	data, meta := extractPacket(t, msg.Body)
	if want, got := maxChunkSize, len(data); got != want {
		t.Fatalf("Len: got %#v, want %#v", got, want)
	}
	if want, got := int64(1), opackInt(meta["dataChunkSequenceNumber"]); !reflect.DeepEqual(got, want) {
		t.Fatalf("Equal: got %#v, want %#v", got, want)
	}
	if want, got := true, meta["isLastDataChunk"]; !reflect.DeepEqual(got, want) {
		t.Fatalf("Equal: got %#v, want %#v", got, want)
	} // single chunk
}

func TestSendMediaFragment_TwoExactChunks(t *testing.T) {
	acc, ctrl := newSessionPair(t)

	fragment := bytes.Repeat([]byte{0xBB}, maxChunkSize*2) // exactly 2 chunks

	go func() {
		if err := acc.SendMediaFragment(1, fragment, 4); err != nil {
			t.Errorf("NoError: %v", err)
			return
		}
	}()

	msg1 := readLargeMsg(t, ctrl)
	_, meta1 := extractPacket(t, msg1.Body)
	if want, got := false, meta1["isLastDataChunk"]; !reflect.DeepEqual(got, want) {
		t.Fatalf("Equal: got %#v, want %#v", got, want)
	}
	if want, got := int64(1), opackInt(meta1["dataChunkSequenceNumber"]); !reflect.DeepEqual(got, want) {
		t.Fatalf("Equal: got %#v, want %#v", got, want)
	}

	msg2 := readLargeMsg(t, ctrl)
	_, meta2 := extractPacket(t, msg2.Body)
	if want, got := true, meta2["isLastDataChunk"]; !reflect.DeepEqual(got, want) {
		t.Fatalf("Equal: got %#v, want %#v", got, want)
	}
	if want, got := int64(2), opackInt(meta2["dataChunkSequenceNumber"]); !reflect.DeepEqual(got, want) {
		t.Fatalf("Equal: got %#v, want %#v", got, want)
	}
}

func TestSendMediaFragment_SequencePreserved(t *testing.T) {
	acc, ctrl := newSessionPair(t)

	// All chunks of a multi-chunk fragment share the same dataSequenceNumber
	totalSize := maxChunkSize + 50
	fragment := bytes.Repeat([]byte{0x11}, totalSize)

	go func() {
		if err := acc.SendMediaFragment(1, fragment, 42); err != nil {
			t.Errorf("NoError: %v", err)
			return
		}
	}()

	msg1 := readLargeMsg(t, ctrl)
	_, meta1 := extractPacket(t, msg1.Body)
	if want, got := int64(42), opackInt(meta1["dataSequenceNumber"]); !reflect.DeepEqual(got, want) {
		t.Fatalf("Equal: got %#v, want %#v", got, want)
	}

	msg2, err := ctrl.ReadMessage() // second chunk is small (50 bytes)
	if err := err; err != nil {
		t.Fatalf("NoError: %v", err)
	}
	_, meta2 := extractPacket(t, msg2.Body)
	if want, got := int64(42), opackInt(meta2["dataSequenceNumber"]); !reflect.DeepEqual(got, want) {
		t.Fatalf("Equal: got %#v, want %#v", got, want)
	}
}

// --- WriteEvent / WriteResponse / WriteRequest round-trip tests ---

func TestWriteEvent_ReadMessage(t *testing.T) {
	acc, ctrl := newSessionPair(t)

	go func() {
		if err := acc.WriteEvent("testProto", "testTopic", map[string]any{
			"key": "value",
		}); err != nil {
			t.Errorf("NoError: %v", err)
			return
		}
	}()

	msg, err := ctrl.ReadMessage()
	if err := err; err != nil {
		t.Fatalf("NoError: %v", err)
	}

	if want, got := "testProto", msg.Protocol; !reflect.DeepEqual(got, want) {
		t.Fatalf("Equal: got %#v, want %#v", got, want)
	}
	if want, got := "testTopic", msg.Topic; !reflect.DeepEqual(got, want) {
		t.Fatalf("Equal: got %#v, want %#v", got, want)
	}
	if !(msg.IsEvent) {
		t.Fatalf("True:  msg.IsEvent")
	}
	if want, got := "value", msg.Body["key"]; !reflect.DeepEqual(got, want) {
		t.Fatalf("Equal: got %#v, want %#v", got, want)
	}
}

func TestWriteResponse_ReadMessage(t *testing.T) {
	acc, ctrl := newSessionPair(t)

	go func() {
		if err := acc.WriteResponse("proto", "topic", 5, 0, map[string]any{"ok": true}); err != nil {
			t.Errorf("NoError: %v", err)
			return
		}
	}()

	msg, err := ctrl.ReadMessage()
	if err := err; err != nil {
		t.Fatalf("NoError: %v", err)
	}

	if want, got := "proto", msg.Protocol; !reflect.DeepEqual(got, want) {
		t.Fatalf("Equal: got %#v, want %#v", got, want)
	}
	if want, got := "topic", msg.Topic; !reflect.DeepEqual(got, want) {
		t.Fatalf("Equal: got %#v, want %#v", got, want)
	}
	if want, got := int64(5), msg.ID; !reflect.DeepEqual(got, want) {
		t.Fatalf("Equal: got %#v, want %#v", got, want)
	}
	if want, got := int64(0), msg.Status; !reflect.DeepEqual(got, want) {
		t.Fatalf("Equal: got %#v, want %#v", got, want)
	}
	if msg.IsEvent {
		t.Fatalf("False:  msg.IsEvent")
	}
	if want, got := true, msg.Body["ok"]; !reflect.DeepEqual(got, want) {
		t.Fatalf("Equal: got %#v, want %#v", got, want)
	}
}

func TestWriteRequest_ReadMessage(t *testing.T) {
	acc, ctrl := newSessionPair(t)

	go func() {
		id, err := acc.WriteRequest("proto", "topic", map[string]any{"x": int64(10)})
		if err := err; err != nil {
			t.Errorf("NoError: %v", err)
			return
		}
		if want, got := int64(1), id; !reflect.DeepEqual(got, want) {
			t.Errorf("Equal: got %#v, want %#v", got, want)
			return
		} // first request
	}()

	msg, err := ctrl.ReadMessage()
	if err := err; err != nil {
		t.Fatalf("NoError: %v", err)
	}

	if want, got := "proto", msg.Protocol; !reflect.DeepEqual(got, want) {
		t.Fatalf("Equal: got %#v, want %#v", got, want)
	}
	if want, got := "topic", msg.Topic; !reflect.DeepEqual(got, want) {
		t.Fatalf("Equal: got %#v, want %#v", got, want)
	}
	if want, got := int64(1), msg.ID; !reflect.DeepEqual(got, want) {
		t.Fatalf("Equal: got %#v, want %#v", got, want)
	}
	if msg.IsEvent {
		t.Fatalf("False:  msg.IsEvent")
	}
}

func TestWriteRequest_IncrementingIDs(t *testing.T) {
	acc, ctrl := newSessionPair(t)

	go func() {
		id1, _ := acc.WriteRequest("p", "t", nil)
		id2, _ := acc.WriteRequest("p", "t", nil)
		id3, _ := acc.WriteRequest("p", "t", nil)
		if want, got := int64(1), id1; !reflect.DeepEqual(got, want) {
			t.Errorf("Equal: got %#v, want %#v", got, want)
			return
		}
		if want, got := int64(2), id2; !reflect.DeepEqual(got, want) {
			t.Errorf("Equal: got %#v, want %#v", got, want)
			return
		}
		if want, got := int64(3), id3; !reflect.DeepEqual(got, want) {
			t.Errorf("Equal: got %#v, want %#v", got, want)
			return
		}
	}()

	for expected := int64(1); expected <= 3; expected++ {
		msg, err := ctrl.ReadMessage()
		if err := err; err != nil {
			t.Fatalf("NoError: %v", err)
		}
		if want, got := expected, msg.ID; !reflect.DeepEqual(got, want) {
			t.Fatalf("Equal: got %#v, want %#v", got, want)
		}
	}
}

func TestWriteEvent_NilBody(t *testing.T) {
	acc, ctrl := newSessionPair(t)

	go func() {
		if err := acc.WriteEvent("p", "t", nil); err != nil {
			t.Errorf("NoError: %v", err)
			return
		}
	}()

	msg, err := ctrl.ReadMessage()
	if err := err; err != nil {
		t.Fatalf("NoError: %v", err)
	}
	if msg.Body == nil {
		t.Fatalf("NotNil:  msg.Body")
	} // nil is replaced with empty map
}

func TestWriteResponse_NilBody(t *testing.T) {
	acc, ctrl := newSessionPair(t)

	go func() {
		if err := acc.WriteResponse("p", "t", 1, 0, nil); err != nil {
			t.Errorf("NoError: %v", err)
			return
		}
	}()

	msg, err := ctrl.ReadMessage()
	if err := err; err != nil {
		t.Fatalf("NoError: %v", err)
	}
	if msg.Body == nil {
		t.Fatalf("NotNil:  msg.Body")
	}
}

// --- Helper tests ---

func TestOpackHelpers(t *testing.T) {
	if want, got := "", opackString(nil); !reflect.DeepEqual(got, want) {
		t.Fatalf("Equal: got %#v, want %#v", got, want)
	}
	if want, got := "", opackString(42); !reflect.DeepEqual(got, want) {
		t.Fatalf("Equal: got %#v, want %#v", got, want)
	}
	if want, got := "hello", opackString("hello"); !reflect.DeepEqual(got, want) {
		t.Fatalf("Equal: got %#v, want %#v", got, want)
	}

	if want, got := int64(0), opackInt(nil); !reflect.DeepEqual(got, want) {
		t.Fatalf("Equal: got %#v, want %#v", got, want)
	}
	if want, got := int64(0), opackInt("not a number"); !reflect.DeepEqual(got, want) {
		t.Fatalf("Equal: got %#v, want %#v", got, want)
	}
	if want, got := int64(42), opackInt(int64(42)); !reflect.DeepEqual(got, want) {
		t.Fatalf("Equal: got %#v, want %#v", got, want)
	}
	if want, got := int64(7), opackInt(int(7)); !reflect.DeepEqual(got, want) {
		t.Fatalf("Equal: got %#v, want %#v", got, want)
	}
	if want, got := int64(3), opackInt(float64(3.9)); !reflect.DeepEqual(got, want) {
		t.Fatalf("Equal: got %#v, want %#v", got, want)
	}
}

// --- Benchmarks ---

func BenchmarkSendMediaFragment_Small(b *testing.B) {
	key := []byte(core.RandString(16, 0))
	salt := core.RandString(32, 0)
	c1, c2 := net.Pipe()
	defer c1.Close()
	defer c2.Close()

	accConn, _ := NewConn(c1, key, salt, false)
	ctrlConn, _ := NewConn(c2, key, salt, true)

	acc := NewSession(accConn)
	fragment := bytes.Repeat([]byte{0xAA}, 2000) // 2KB typical P-frame fragment

	go func() {
		buf := make([]byte, 64*1024)
		for {
			if _, err := ctrlConn.Read(buf); err != nil {
				return
			}
		}
	}()

	b.SetBytes(int64(len(fragment)))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = acc.SendMediaFragment(1, fragment, i)
	}
}

func BenchmarkSendMediaFragment_Large(b *testing.B) {
	key := []byte(core.RandString(16, 0))
	salt := core.RandString(32, 0)
	c1, c2 := net.Pipe()
	defer c1.Close()
	defer c2.Close()

	accConn, _ := NewConn(c1, key, salt, false)
	ctrlConn, _ := NewConn(c2, key, salt, true)

	acc := NewSession(accConn)
	fragment := bytes.Repeat([]byte{0xBB}, 5*1024*1024) // 5MB typical GOP

	go func() {
		buf := make([]byte, 512*1024)
		for {
			if _, err := ctrlConn.Read(buf); err != nil {
				return
			}
		}
	}()

	b.SetBytes(int64(len(fragment)))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = acc.SendMediaFragment(1, fragment, i)
	}
}

func BenchmarkOpackMarshal_MediaBody(b *testing.B) {
	data := bytes.Repeat([]byte{0xCC}, maxChunkSize)
	body := map[string]any{
		"streamId": 1,
		"packets": []any{
			map[string]any{
				"data": data,
				"metadata": map[string]any{
					"dataType":                "mediaFragment",
					"dataSequenceNumber":      42,
					"dataChunkSequenceNumber": 1,
					"isLastDataChunk":         true,
					"dataTotalSize":           len(data),
				},
			},
		},
	}

	b.SetBytes(int64(len(data)))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		OpackMarshal(body)
	}
}

func BenchmarkWriteMessage(b *testing.B) {
	key := []byte(core.RandString(16, 0))
	salt := core.RandString(32, 0)
	c1, c2 := net.Pipe()
	defer c1.Close()
	defer c2.Close()

	accConn, _ := NewConn(c1, key, salt, false)
	ctrlConn, _ := NewConn(c2, key, salt, true)

	acc := NewSession(accConn)

	go func() {
		buf := make([]byte, 64*1024)
		for {
			if _, err := ctrlConn.Read(buf); err != nil {
				return
			}
		}
	}()

	header := map[string]any{"protocol": "dataSend", "event": "data"}
	body := map[string]any{"streamId": 1, "test": true}

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = acc.WriteMessage(header, body)
	}
}
