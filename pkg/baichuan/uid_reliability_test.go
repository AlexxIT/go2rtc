package baichuan

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"testing"
	"time"
)

func TestUIDConnSelectiveAcknowledgement(t *testing.T) {
	conn, camera := newTestUIDConn(t, time.Second)
	payload := make([]byte, (uidMTU-uidDataHeader)*2+1)
	if _, err := conn.Write(payload); err != nil {
		t.Fatal(err)
	}
	for range 3 {
		_ = readUIDPacket(t, camera, time.Second)
	}
	// Only the first two entries describe outstanding IDs. A nonzero tail
	// must neither invalidate the cumulative base nor acknowledge the hole.
	selective := bytes.Repeat([]byte{1}, 2*uidSendWindow)
	selective[0] = 0
	sendUIDAck(t, camera, conn, 0, selective)
	waitForUIDSend(t, conn, func() bool {
		return conn.sendCount == 1 && conn.sendSlots[1].used
	})
	sendUIDAck(t, camera, conn, 1, nil)
	waitForUIDSendDrain(t, conn)
}

func TestUIDConnRejectsFutureAcknowledgement(t *testing.T) {
	conn, camera := newTestUIDConn(t, time.Second)
	if _, err := conn.Write([]byte("request")); err != nil {
		t.Fatal(err)
	}
	_ = readUIDPacket(t, camera, time.Second)
	ack, err := marshalUIDAck(conn.clientID, 1, nil, uidSendWindow)
	requireNoError(t, err)
	parsed, err := parseUIDPacket(ack, uidSendWindow)
	requireNoError(t, err)
	conn.handleUIDAck(parsed)
	conn.sendMu.Lock()
	pending := conn.sendCount
	conn.sendMu.Unlock()
	if pending != 1 {
		t.Fatalf("future ACK changed send window: pending=%d", pending)
	}
	sendUIDAck(t, camera, conn, 0, nil)
	waitForUIDSendDrain(t, conn)
}

func TestUIDConnAcknowledgementTimeoutIsTerminal(t *testing.T) {
	now := time.Now()
	s := uidConn{timeout: time.Second}
	s.sendSlots[0] = uidSendSlot{used: true, firstSend: now.Add(-s.timeout), lastSend: now, interval: uidRetransmit}
	if err := s.retransmitUID(now); err == nil {
		t.Fatal("ACK timeout waited for the next retry")
	}

	conn, _ := newTestUIDConn(t, 120*time.Millisecond)
	if _, err := conn.Write([]byte("request")); err != nil {
		t.Fatal(err)
	}
	select {
	case <-conn.done:
	case <-time.After(time.Second):
		t.Fatal("missing acknowledgement did not close transport")
	}
	if err := conn.readError(); err == nil || !strings.Contains(err.Error(), "acknowledgement timed out") {
		t.Fatalf("unexpected terminal error: %v", err)
	}
}

func TestUIDConnCameraDisconnectIsTerminal(t *testing.T) {
	conn, camera := newTestUIDConn(t, time.Second)
	sendUIDData(t, camera, conn, 0, []byte("A"))
	sendUIDData(t, camera, conn, 2, []byte("C"))
	if ack := readUIDPacket(t, camera, time.Second); ack.magic != uidMagicAck || ack.packetID != 0 {
		t.Fatalf("expected ACK through first packet: %+v", ack)
	}
	payload := fmt.Appendf(nil, "<P2P><D2C_DISC><cid>%d</cid><did>%d</did></D2C_DISC></P2P>", conn.clientID, conn.cameraID)
	const transaction = 17
	xorUID(payload, payload, transaction)
	packet, err := marshalUIDDiscovery(transaction, payload)
	requireNoError(t, err)
	writeUIDPacket(t, camera, conn, packet)
	select {
	case <-conn.done:
	case <-time.After(time.Second):
		t.Fatal("camera disconnect did not close transport")
	}
	var data [1]byte
	if n, err := conn.Read(data[:]); n != 1 || err != nil || data[0] != 'A' {
		t.Fatalf("lost ordered reply: %q, %v", data, err)
	}
	if n, err := conn.Read(data[:]); n != 0 || !errors.Is(err, errUIDPeerClosed) {
		t.Fatalf("unexpected terminal error: %v", err)
	}
}

func TestUIDConnRetriesLostGapAcknowledgement(t *testing.T) {
	conn, camera := newTestUIDConn(t, time.Second)
	sendUIDData(t, camera, conn, 0, []byte("A"))
	data := make([]byte, 1)
	if _, err := io.ReadFull(conn, data); err != nil || string(data) != "A" {
		t.Fatalf("first delivery = %q, %v", data, err)
	}
	sendUIDData(t, camera, conn, 2, []byte("C"))
	first := readUIDPacket(t, camera, time.Second)
	if len(first.payload) == 0 {
		first = readUIDPacket(t, camera, time.Second)
	}
	if first.magic != uidMagicAck || first.packetID != 0 || !bytes.Equal(first.payload, []byte{0, 1}) {
		t.Fatalf("gap ACK = %+v", first)
	}
	// Drop this ACK. With no more inbound traffic, maintenance must repeat it.
	retry := readUIDPacket(t, camera, time.Second)
	if retry.magic != first.magic || retry.packetID != first.packetID ||
		!bytes.Equal(retry.payload, first.payload) {
		t.Fatalf("gap retry changed: first=%+v retry=%+v", first, retry)
	}
	sendUIDData(t, camera, conn, 1, []byte("B"))
	data = make([]byte, 2)
	if _, err := io.ReadFull(conn, data); err != nil || string(data) != "BC" {
		t.Fatalf("gap delivery = %q, %v", data, err)
	}
	for {
		ack := readUIDPacket(t, camera, time.Second)
		if ack.packetID == 2 {
			if len(ack.payload) != 0 {
				t.Fatalf("resolved ACK = %+v", ack)
			}
			break
		}
	}
	_ = camera.SetReadDeadline(time.Now().Add(2 * uidRetransmit))
	if _, _, err := camera.ReadFromUDPAddrPort(make([]byte, uidMTU)); !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("resolved gap kept retrying: %v", err)
	}
	requireNoError(t, conn.Close())
}

func TestUIDConnExpiredWriteDeadlinePreservesReceiveAndMaintenance(t *testing.T) {
	conn, camera := newTestUIDConn(t, time.Second)
	if _, err := conn.Write([]byte("accepted")); err != nil {
		t.Fatal(err)
	}
	first := readUIDPacket(t, camera, time.Second)
	if first.magic != uidMagicData || first.connectionID != conn.cameraID ||
		first.packetID != 0 || string(first.payload) != "accepted" {
		t.Fatalf("unexpected initial data: %+v", first)
	}
	requireNoError(t, conn.SetWriteDeadline(time.Now().Add(-time.Second)))
	if n, err := conn.Write([]byte("expired")); n != 0 || !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("expired admission = %d, %v", n, err)
	}
	sendUIDData(t, camera, conn, 0, []byte("A"))
	sendUIDData(t, camera, conn, 2, []byte("C"))
	data := make([]byte, 1)
	read := startUIDRead(func() (int, error) { return io.ReadFull(conn, data) })
	if _, err := awaitUIDRead(t, read, time.Second); err != nil || string(data) != "A" {
		t.Fatalf("read after write expiry = %q, %v", data, err)
	}
	ackCount, retransmitted := 0, false
	for ackCount < 2 || !retransmitted {
		packet := readUIDPacket(t, camera, time.Second)
		switch packet.magic {
		case uidMagicData:
			if packet.connectionID != first.connectionID || packet.packetID != first.packetID ||
				!bytes.Equal(packet.payload, first.payload) {
				t.Fatalf("accepted retransmit changed: %+v", packet)
			}
			retransmitted = true
		case uidMagicAck:
			if packet.packetID == 0 && bytes.Equal(packet.payload, []byte{0, 1}) {
				ackCount++
			}
		}
	}
	sendUIDAck(t, camera, conn, first.packetID, nil)
	waitForUIDSendDrain(t, conn)
	select {
	case <-conn.done:
		t.Fatalf("application deadline closed transport: %v", conn.readError())
	default:
	}
	requireNoError(t, conn.SetWriteDeadline(time.Time{}))
	if _, err := conn.Write([]byte("resumed")); err != nil {
		t.Fatal(err)
	}
}
