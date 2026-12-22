package baichuan

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"os"
	"testing"
	"time"
)

func TestUIDConnOrdersDataAndAcknowledges(t *testing.T) {
	conn, camera := newTestUIDConn(t, time.Second)
	sendUIDData(t, camera, conn, 1, []byte("B"))
	packet := readUIDPacket(t, camera, time.Second)
	if packet.magic != uidMagicAck || packet.connectionID != conn.cameraID ||
		packet.packetID != math.MaxUint32 || !bytes.Equal(packet.payload, []byte{0, 1}) {
		t.Fatalf("unexpected ACK before first packet: %+v", packet)
	}
	sendUIDData(t, camera, conn, 0, []byte("A"))
	b := make([]byte, 2)
	if _, err := io.ReadFull(conn, b); err != nil {
		t.Fatal(err)
	}
	if string(b) != "AB" {
		t.Fatalf("unexpected ordered data: %q", b)
	}
	// A repeated gap ACK may already be in flight.
	for range 3 {
		packet = readUIDPacket(t, camera, time.Second)
		if packet.packetID != math.MaxUint32 {
			break
		}
	}
	if packet.magic != uidMagicAck || packet.connectionID != conn.cameraID ||
		packet.packetID != 1 || len(packet.payload) != 0 {
		t.Fatalf("unexpected ACK: %+v", packet)
	}

	sendUIDData(t, camera, conn, 0, []byte("A"))
	assertNoUIDData(t, conn)
}

func TestUIDAckReportsReceiveRate(t *testing.T) {
	start := time.Unix(1, 0)
	conn := uidConn{readQueue: make(chan uidChunk, 2), receiveRateAt: start}
	// Include duplicates before and after delivery and an out-of-window packet.
	for _, packet := range []struct {
		id, size uint32
		accepted bool
	}{
		{1, 320, true},
		{1, 100, false},
		{uidReceiveWindow, 100, false},
		{0, 680, true},
		{0, 100, false},
	} {
		b := new(uidBuffer)
		if accepted := conn.handleUIDData(uidPacket{packetID: packet.id, payload: b[:packet.size]}, b); accepted != packet.accepted {
			t.Fatalf("packet %d accepted=%t, want %t", packet.id, accepted, packet.accepted)
		}
	}
	if rate := conn.uidAckRate(start.Add(500 * time.Millisecond)); rate != 0 {
		t.Fatalf("reported a rate before a full sample: %d", rate)
	}
	rate := conn.uidAckRate(start.Add(2 * time.Second))
	if rate != 500 || conn.uidAckRate(start.Add(2500*time.Millisecond)) != rate {
		t.Fatalf("expected 500 unique payload bytes per second through the next ACK, got %d", rate)
	}
	var wire [uidAckHeader + 1]byte
	if _, err := encodeUIDAck(wire[:], 42, 1, rate, []byte{1}, uidReceiveWindow); err != nil {
		t.Fatal(err)
	}
	if field := binary.LittleEndian.Uint32(wire[20:24]); field != rate || wire[uidAckHeader] != 1 {
		t.Fatalf("incorrect UID ACK rate or selective payload: %d, %d", field, wire[uidAckHeader])
	}
	if rate = conn.uidAckRate(start.Add(3 * time.Second)); rate != 0 {
		t.Fatalf("reported a nonzero rate for an empty interval: %d", rate)
	}
}

func TestUIDConnDeadlinesAndClose(t *testing.T) {
	conn, _ := newTestUIDConn(t, time.Second)
	requireNoError(t, conn.SetWriteDeadline(time.Now().Add(20*time.Millisecond)))
	payload := make([]byte, (uidMTU-uidDataHeader)*(uidSendWindow+1))
	n, err := conn.Write(payload)
	if !errors.Is(err, os.ErrDeadlineExceeded) || n != (uidMTU-uidDataHeader)*uidSendWindow {
		t.Fatalf("unexpected bounded write: n=%d err=%v", n, err)
	}
	read := startUIDRead(func() (int, error) { return conn.Read(make([]byte, 1)) })
	if err = conn.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err = awaitUIDRead(t, read, time.Second); !errors.Is(err, io.EOF) {
		t.Fatalf("unexpected pending read result after close: %v", err)
	}
	if _, err = conn.Read(make([]byte, 1)); !errors.Is(err, io.EOF) {
		t.Fatalf("unexpected closed read: %v", err)
	}
	if _, err = conn.Write([]byte{1}); !errors.Is(err, io.ErrClosedPipe) {
		t.Fatalf("unexpected closed write: %v", err)
	}
}

func TestUIDConnIgnoresWrongEndpoint(t *testing.T) {
	conn, camera := newTestUIDConn(t, time.Second)
	spoof := listenLoopbackUDP(t)
	packet, err := marshalUIDData(conn.clientID, 0, []byte("spoof"), uidMTU-uidDataHeader)
	requireNoError(t, err)
	if _, err = spoof.WriteToUDPAddrPort(packet, conn.conn.LocalAddr().(*net.UDPAddr).AddrPort()); err != nil {
		t.Fatal(err)
	}
	writeUIDPacket(t, camera, conn, []byte{1, 2, 3, 4})
	assertNoUIDData(t, conn)
}

func TestUIDConnSequenceWrap(t *testing.T) {
	conn, camera := newTestUIDConn(t, time.Second)
	conn.sendMu.Lock()
	conn.nextSend = math.MaxUint32
	conn.sendMu.Unlock()
	payload := make([]byte, uidMTU-uidDataHeader+1)
	if _, err := conn.Write(payload); err != nil {
		t.Fatal(err)
	}
	first := readUIDPacket(t, camera, time.Second)
	second := readUIDPacket(t, camera, time.Second)
	if first.packetID != math.MaxUint32 || second.packetID != 0 {
		t.Fatalf("send sequence did not wrap: %d %d", first.packetID, second.packetID)
	}
	sendUIDAck(t, camera, conn, 0, nil)
	waitForUIDSendDrain(t, conn)

	conn.receiveMu.Lock()
	conn.nextReceive = math.MaxUint32
	conn.receiveMu.Unlock()
	sendUIDData(t, camera, conn, 0, []byte("B"))
	sendUIDData(t, camera, conn, math.MaxUint32, []byte("A"))
	b := make([]byte, 2)
	if _, err := io.ReadFull(conn, b); err != nil || string(b) != "AB" {
		t.Fatalf("receive sequence did not wrap: %q %v", b, err)
	}
}

func TestUIDConnReadQueueOverflowIsTerminal(t *testing.T) {
	conn, _ := newTestUIDConn(t, time.Second)
	for packetID := uint32(0); packetID <= uidReadQueue; packetID++ {
		b := conn.getBuffer()
		packet, err := encodeUIDData(b[:], conn.clientID, packetID, []byte{1}, 1)
		requireNoError(t, err)
		parsed, err := parseUIDPacket(packet, 1)
		requireNoError(t, err)
		if !conn.handleUIDData(parsed, b) {
			conn.putBuffer(b)
		}
	}
	select {
	case <-conn.done:
	case <-time.After(time.Second):
		t.Fatal("overflow did not close connection")
	}
	if n, err := conn.Read(make([]byte, 1)); n != 0 || !errors.Is(err, errUIDReadOverflow) {
		t.Fatalf("unexpected overflow result: %d, %v", n, err)
	}
}

func TestUIDConnRejectsOversizedDatagrams(t *testing.T) {
	for _, size := range []int{uidMTU, uidMTU + 1} {
		t.Run(fmt.Sprint(size), func(t *testing.T) {
			conn, camera := newTestUIDConn(t, time.Second)
			payload := bytes.Repeat([]byte{0xa5}, uidMTU-uidDataHeader)
			packet, err := marshalUIDData(conn.clientID, 0, payload, uidMTU-uidDataHeader)
			requireNoError(t, err)
			packet = append(packet, make([]byte, size-len(packet))...)
			if _, err = parseUIDPacket(packet, uidMTU-uidDataHeader); (err == nil) != (size == uidMTU) {
				t.Fatalf("parser size %d: %v", size, err)
			}
			writeUIDPacket(t, camera, conn, packet)
			want := payload
			if size > uidMTU {
				want = []byte("valid")
				sendUIDData(t, camera, conn, 0, want)
			}
			b := make([]byte, uidMTU)
			read := startUIDRead(func() (int, error) { return conn.Read(b) })
			n, err := awaitUIDRead(t, read, time.Second)
			if err != nil || !bytes.Equal(b[:n], want) {
				t.Fatalf("size %d changed sequence 0: bytes=%d err=%v", size, n, err)
			}
		})
	}
}

type uidReadResult struct {
	n   int
	err error
}

func startUIDRead(read func() (int, error)) <-chan uidReadResult {
	done := make(chan uidReadResult, 1)
	go func() {
		n, err := read()
		done <- uidReadResult{n, err}
	}()
	return done
}

func awaitUIDRead(t *testing.T, read <-chan uidReadResult, timeout time.Duration) (int, error) {
	t.Helper()
	select {
	case result := <-read:
		return result.n, result.err
	case <-time.After(timeout):
		t.Fatal("UID reader did not return")
		return 0, nil
	}
}

func assertNoUIDData(t *testing.T, conn *uidConn) {
	t.Helper()
	select {
	case chunk := <-conn.readQueue:
		t.Fatalf("unexpected UID data: %d bytes", len(chunk.data))
	case <-conn.done:
		t.Fatalf("UID connection closed: %v", conn.readError())
	case <-time.After(50 * time.Millisecond):
	}
}

func listenLoopbackUDP(t *testing.T) *net.UDPConn {
	t.Helper()
	conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	requireNoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	return conn
}

func newTestUIDConn(t *testing.T, timeout time.Duration) (*uidConn, *net.UDPConn) {
	t.Helper()
	client, camera := listenLoopbackUDP(t), listenLoopbackUDP(t)
	discovery := &uidDiscovery{
		conn: client, remote: camera.LocalAddr().(*net.UDPAddr).AddrPort(),
		clientID: 1001, cameraID: 2002,
	}
	conn, err := newUIDConn(discovery, timeout)
	requireNoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	return conn, camera
}

func sendUIDData(t *testing.T, camera *net.UDPConn, conn *uidConn, packetID uint32, payload []byte) {
	t.Helper()
	packet, err := marshalUIDData(conn.clientID, packetID, payload, uidMTU-uidDataHeader)
	requireNoError(t, err)
	writeUIDPacket(t, camera, conn, packet)
}

func sendUIDAck(t *testing.T, camera *net.UDPConn, conn *uidConn, packetID uint32, payload []byte) {
	t.Helper()
	packet, err := marshalUIDAck(conn.clientID, packetID, payload, uidMTU-uidAckHeader)
	requireNoError(t, err)
	writeUIDPacket(t, camera, conn, packet)
}

func writeUIDPacket(t *testing.T, camera *net.UDPConn, conn *uidConn, packet []byte) {
	t.Helper()
	if _, err := camera.WriteToUDPAddrPort(packet, conn.conn.LocalAddr().(*net.UDPAddr).AddrPort()); err != nil {
		t.Fatal(err)
	}
}

func readUIDPacket(t *testing.T, camera *net.UDPConn, timeout time.Duration) uidPacket {
	t.Helper()
	requireNoError(t, camera.SetReadDeadline(time.Now().Add(timeout)))
	b := make([]byte, uidMTU)
	n, _, err := camera.ReadFromUDPAddrPort(b)
	requireNoError(t, err)
	packet, err := parseUIDPacket(b[:n], uidMTU-uidDataHeader)
	requireNoError(t, err)
	return packet
}

func waitForUIDSendDrain(t *testing.T, conn *uidConn) {
	t.Helper()
	waitForUIDSend(t, conn, func() bool { return conn.sendCount == 0 })
}

func waitForUIDSend(t *testing.T, conn *uidConn, ready func() bool) {
	t.Helper()
	waitFor(t, time.Second, func() bool {
		conn.sendMu.Lock()
		defer conn.sendMu.Unlock()
		return ready()
	})
}

func waitFor(t *testing.T, timeout time.Duration, ready func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for !ready() {
		if !time.Now().Before(deadline) {
			t.Fatal("condition timed out")
		}
		time.Sleep(time.Millisecond)
	}
}
