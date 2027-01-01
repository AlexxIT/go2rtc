package dvrip

import (
	"bytes"
	"encoding/binary"
	"io"
	"net"
	"testing"
)

func TestForceIframe(t *testing.T) {
	conn, peer := net.Pipe()
	defer conn.Close()
	defer peer.Close()

	client := &Client{conn: conn, session: 0x1234, seq: 7, channel: 2, streamType: 1}

	done := make(chan error, 1)
	go func() { done <- client.ForceIframe() }()

	header := make([]byte, 20)
	if _, err := io.ReadFull(peer, header); err != nil {
		t.Fatal(err)
	}
	body := make([]byte, binary.LittleEndian.Uint32(header[16:]))
	if _, err := io.ReadFull(peer, body); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}

	if header[0] != 255 || binary.LittleEndian.Uint32(header[4:]) != 0x1234 || binary.LittleEndian.Uint32(header[8:]) != 7 {
		t.Fatalf("wrong header: %x", header)
	}
	if header[12] != 2 || header[13] != 1 {
		t.Fatalf("channel/stream = %d/%d, want 2/1", header[12], header[13])
	}
	if cmd := binary.LittleEndian.Uint16(header[14:]); cmd != OPForceIframe {
		t.Fatalf("cmd = %d, want %d", cmd, OPForceIframe)
	}
	if want := `{"Name":"OPForceIframe","SessionID":"0x00001234"}` + "\n\x00"; string(body) != want {
		t.Fatalf("body = %q, want %q", body, want)
	}
}

func TestReadPacketSkipsForceIframeReply(t *testing.T) {
	chunk := func(cmd uint16, payload []byte) []byte {
		b := make([]byte, 20)
		b[0] = 255
		binary.LittleEndian.PutUint16(b[14:], cmd)
		binary.LittleEndian.PutUint32(b[16:], uint32(len(payload)))
		return append(b, payload...)
	}

	audio := []byte{0, 0, 1, 0xFA, 14, 2, 8, 0}
	audio = append(audio, bytes.Repeat([]byte{1}, 8)...)
	reply := chunk(OPForceIframeReply, []byte(`{"Name":"","Ret":100}`+"\n\x00"))

	// the reply arrives between two chunks of one media packet
	var stream []byte
	stream = append(stream, chunk(1412, audio[:10])...)
	stream = append(stream, reply...)
	stream = append(stream, chunk(1412, audio[10:])...)

	conn, peer := net.Pipe()
	defer conn.Close()
	defer peer.Close()

	client := &Client{conn: conn, rd: bytes.NewReader(stream)}

	pType, payload, err := client.ReadPacket()
	if err != nil {
		t.Fatal(err)
	}
	if pType != 0xFA || !bytes.Equal(payload, audio) {
		t.Fatalf("got type %X payload %x, want FA %x", pType, payload, audio)
	}
}
