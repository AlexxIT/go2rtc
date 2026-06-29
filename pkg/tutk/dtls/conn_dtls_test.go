package dtls

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/AlexxIT/go2rtc/pkg/tutk"
	"github.com/pion/dtls/v3"
)

// dtlsPair connects a DTLS client and server through in-memory channels.
func dtlsPair(t *testing.T, ctx context.Context) (client, server *dtls.Conn) {
	t.Helper()
	ctx, cancel := context.WithCancel(ctx)
	t.Cleanup(cancel)
	hsCtx, stopHandshake := context.WithTimeout(ctx, 5*time.Second)
	defer stopHandshake()

	psk := DerivePSK("test")
	addr := &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)}
	toClient := make(chan []byte, 1024)
	toServer := make(chan []byte, 1024)
	forward := func(ch chan []byte) func([]byte, uint8) error {
		return func(b []byte, _ uint8) error {
			select {
			case ch <- append([]byte(nil), b...):
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		}
	}

	// Stand in for the camera: a server offering the client's custom suite.
	adapter := &channelAdapter{ctx: ctx, addr: addr, writeFn: forward(toClient), readChan: toServer}
	server, err := dtls.Server(adapter, addr, buildDTLSConfig(psk, false))
	if err != nil {
		t.Fatal(err)
	}
	errs := make(chan error, 1)
	done := make(chan struct{})
	t.Cleanup(func() {
		cancel() // unblock channel reads and writes before closing either peer
		<-done
		_ = server.Close()
		if client != nil {
			_ = client.Close()
		}
	})
	go func() {
		defer close(done)
		errs <- server.HandshakeContext(hsCtx)
	}()

	// NewDTLSClient has its own five-second handshake timeout. Keep the
	// transport context alive after the handshake has completed.
	client, err = NewDTLSClient(ctx, iotcChannelMain, addr, forward(toServer), toClient, psk)
	if err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-errs:
		if err != nil {
			t.Fatal(err)
		}
	case <-hsCtx.Done():
		t.Fatal(hsCtx.Err())
	}
	return client, server
}

// Close clears clientConn while the ACK ticker started by AVClientStart is
// still running. Run with -race: the ticker must not read the field unlocked.
func TestCloseWhileAckTickerRunning(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	client, server := dtlsPair(t, ctx)
	acks := make(chan struct{}, 2)
	readerDone := make(chan struct{})
	t.Cleanup(func() {
		_ = server.Close()
		<-readerDone
	})
	go func() {
		defer close(readerDone)
		buf := make([]byte, 2048)
		for {
			n, err := server.Read(buf)
			if err != nil {
				return
			}
			if n >= 2 && binary.LittleEndian.Uint16(buf) == magicACK {
				select {
				case acks <- struct{}{}:
				default:
				}
			}
		}
	}()

	udp, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = udp.Close() })

	connCtx, connCancel := context.WithCancel(ctx)
	c := &DTLSConn{
		conn:       udp,
		ctx:        connCtx,
		cancel:     connCancel,
		clientConn: client,
		rawCmd:     make(chan []byte, 1),
	}

	t.Cleanup(func() {
		if c.getClientConn() != nil {
			_ = c.Close()
		}
	})

	resp := make([]byte, 32)
	binary.LittleEndian.PutUint16(resp, magicAVLoginResp)
	c.rawCmd <- resp

	if err := c.AVClientStart(time.Second); err != nil {
		t.Fatal(err)
	}

	// Wait for the initial ACK and at least one ACK from the ticker.
	timer := time.NewTimer(time.Second)
	defer timer.Stop()
	for range 2 {
		select {
		case <-acks:
		case <-timer.C:
			t.Fatal("ACK ticker did not send a packet")
		}
	}
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	if got := c.getClientConn(); got != nil {
		t.Fatalf("c.getClientConn() = %v, want nil", got)
	}
}

func TestAVRecvFrameDataHonorsDeadline(t *testing.T) {
	conn := newRecvDeadlineTestConn(t)
	if err := conn.SetDeadline(time.Now().Add(100 * time.Millisecond)); err != nil {
		t.Fatal(err)
	}

	checkRecvFrameError(t, conn, os.ErrDeadlineExceeded)
}

func TestAVRecvFrameDataExpiredDeadline(t *testing.T) {
	conn := newRecvDeadlineTestConn(t)
	if err := conn.SetDeadline(time.Now().Add(-time.Second)); err != nil {
		t.Fatal(err)
	}

	checkRecvFrameError(t, conn, os.ErrDeadlineExceeded)
}

func TestAVRecvFrameDataClearDeadline(t *testing.T) {
	conn := newRecvDeadlineTestConn(t)
	if err := conn.SetDeadline(time.Now().Add(-time.Second)); err != nil {
		t.Fatal(err)
	}
	if err := conn.SetDeadline(time.Time{}); err != nil {
		t.Fatal(err)
	}
	if ns := conn.recvDeadline.Load(); ns != 0 {
		t.Fatalf("deadline not cleared: %d", ns)
	}

	conn.cancel()
	checkRecvFrameError(t, conn, io.EOF)
}

func TestAVRecvFrameDataCanceled(t *testing.T) {
	conn := newRecvDeadlineTestConn(t)
	if err := conn.SetDeadline(time.Now().Add(time.Minute)); err != nil {
		t.Fatal(err)
	}

	conn.cancel()
	checkRecvFrameError(t, conn, io.EOF)
}

func newRecvDeadlineTestConn(t *testing.T) *DTLSConn {
	t.Helper()

	udp, err := net.ListenUDP("udp", nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = udp.Close() })

	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)

	return &DTLSConn{
		conn:   udp,
		frames: tutk.NewFrameHandler(false),
		ctx:    ctx,
		cancel: cancel,
	}
}

func checkRecvFrameError(t *testing.T, conn *DTLSConn, want error) {
	t.Helper()

	done := make(chan error, 1)
	go func() {
		_, err := conn.AVRecvFrameData()
		done <- err
	}()

	select {
	case err := <-done:
		if !errors.Is(err, want) {
			t.Fatalf("got error %v, want %v", err, want)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("AVRecvFrameData is still blocked")
	}
}

// TestMsgAudioFrame locks the on-wire layout of the two-way-audio (intercom)
// frame the backchannel sends to the camera. The byte offsets here were
// reverse-engineered from captures, so a golden test guards against accidental
// drift when the surrounding code changes.
func TestMsgAudioFrame(t *testing.T) {
	c := &DTLSConn{}
	payload := []byte("\x01\x02\x03\x04")

	frame := c.msgAudioFrame(payload, 0, tutk.CodecPCMU, 8000, 1)

	if got, want := len(frame), 36+len(payload)+16; got != want {
		t.Fatalf("len(frame) = %d, want %d", got, want)
	}

	u16 := func(b []byte) uint16 { return binary.LittleEndian.Uint16(b) }
	u32 := func(b []byte) uint32 { return binary.LittleEndian.Uint32(b) }

	// Outer header.
	if frame[0] != tutk.ChannelAudio {
		t.Fatalf("frame[0] = 0x%02x, want 0x%02x", frame[0], tutk.ChannelAudio)
	}
	if frame[1] != tutk.FrameTypeStartAlt {
		t.Fatalf("frame[1] = 0x%02x, want 0x%02x", frame[1], tutk.FrameTypeStartAlt)
	}
	if got := u16(frame[2:]); got != 0x000c {
		t.Fatalf("frame[2:] = 0x%04x, want 0x000c", got)
	}
	if got := u32(frame[4:]); got != 1 {
		t.Fatalf("audioSeq = %d, want 1", got)
	}
	if got := u32(frame[12:]); got != 0x00000001 {
		t.Fatalf("first-frame marker = 0x%08x, want 0x00000001", got)
	}

	// Inner header.
	if frame[16] != tutk.ChannelAudio {
		t.Fatalf("frame[16] = 0x%02x, want 0x%02x", frame[16], tutk.ChannelAudio)
	}
	if frame[17] != tutk.FrameTypeEndSingle {
		t.Fatalf("frame[17] = 0x%02x, want 0x%02x", frame[17], tutk.FrameTypeEndSingle)
	}
	if got := u16(frame[20:]); got != 1 {
		t.Fatalf("pkt_total = %d, want 1", got)
	}
	if got, want := u32(frame[24:]), uint32(len(payload)+16); got != want {
		t.Fatalf("frame[24:] = %d, want %d", got, want)
	}
	if got := u32(frame[32:]); got != 1 {
		t.Fatalf("audioFrameNo = %d, want 1", got)
	}

	// Payload then 16-byte FrameInfo trailer.
	if got := frame[36 : 36+len(payload)]; !bytes.Equal(got, payload) {
		t.Fatalf("payload = %x, want %x", got, payload)
	}
	fi := frame[36+len(payload):]
	if fi[0] != tutk.CodecPCMU {
		t.Fatalf("fi[0] = 0x%02x, want 0x%02x", fi[0], tutk.CodecPCMU)
	}
	// flags: [3:2]=sampleRateIdx(8000->0), bit1 16-bit set, bit0 stereo unset.
	if fi[2] != 0x02 {
		t.Fatalf("fi[2] = 0x%02x, want 0x02", fi[2])
	}

	// Second frame advances the sequence/frame counters and flips the marker.
	frame2 := c.msgAudioFrame(payload, 0, tutk.CodecPCMU, 8000, 1)
	if got := u32(frame2[4:]); got != 2 {
		t.Fatalf("audioSeq = %d, want 2", got)
	}
	if got := u32(frame2[12:]); got != 0x00100001 {
		t.Fatalf("non-first marker = 0x%08x, want 0x00100001", got)
	}
	if got := u32(frame2[32:]); got != 2 {
		t.Fatalf("audioFrameNo = %d, want 2", got)
	}
	if got := u16(frame2[18:]); got != 1 {
		t.Fatalf("prevFrame = %d, want 1", got)
	}
}

func TestDerivePSK(t *testing.T) {
	// PSK is SHA256(enr) truncated at the first NUL byte (C-string semantics).
	psk := DerivePSK("test-enr-value")
	if len(psk) != 32 {
		t.Fatalf("len(psk) = %d, want 32", len(psk))
	}
	if got := DerivePSK("test-enr-value"); !bytes.Equal(got, psk) {
		t.Fatalf("DerivePSK not deterministic: %x != %x", got, psk)
	}
}

func TestCalculateAuthKey(t *testing.T) {
	// Auth key is URL-safe-ish base64 of SHA256(enr+upper(mac))[:6] with
	// +/= remapped. MAC case must not matter.
	k1 := CalculateAuthKey("enr123", "aabbccddeeff")
	k2 := CalculateAuthKey("enr123", "AABBCCDDEEFF")
	if !bytes.Equal(k1, k2) {
		t.Fatalf("auth key depends on MAC case: %q != %q", k1, k2)
	}
	if len(k1) != 8 { // base64 of 6 bytes
		t.Fatalf("len(k1) = %d, want 8", len(k1))
	}
	if strings.ContainsAny(string(k1), "+/=") {
		t.Fatalf("auth key %q contains +, / or =", k1)
	}
}
