package wyze

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/AlexxIT/go2rtc/pkg/tutk"
)

// tutkTransport drives a non-DTLS ("TransCode" firmware) Wyze camera over the
// plain TUTK P2P link. It carries the same Wyze HL K-command protocol as the
// DTLS path, but the AV login is handled by tutk.Dial and HL commands ride
// inside TUTK IOCtrl messages instead of DTLS records.
//
// The AV login and the HL ctrl_type follow wyzecam (mrlt8/docker-wyze-bridge,
// iotc.py and tutk_ioctl_mux.py), which streams these cameras. Seen to work
// on WYZEC1 firmware 3.9.4.35. Verbose mode logs the AV login reply and every
// incoming ctrl_type.
//
// Intercom is disabled here; video + listen-only audio only.
type tutkTransport struct {
	conn    *tutk.Conn
	hlType  uint32
	verbose bool

	videoTS tsAccum
	audioTS tsAccum

	ioctlSem  chan struct{}
	ioctlOnce sync.Once

	// recvDeadline limits AVRecvFrameData, in Unix nanoseconds; zero means none.
	recvDeadline atomic.Int64

	closeMu sync.Mutex
	closed  bool
}

// socketGrace keeps the socket open past the frame read deadline. A socket
// timeout ends the TUTK worker and the session, so a probe that stops at its
// deadline to wait no longer for audio would lose the stream.
const socketGrace = 10 * time.Second

// AV login credentials of a non-DTLS camera. wyzecam uses these, not the
// ENR, when the camera has no DTLS.
const (
	tutkCredUser = "admin"
	tutkCredPass = "888888"
)

// defaultHLType is the IOCtrl ctrl_type that wraps an HL K-command:
// IOTYPE_USER_DEFINED_START. The URL hltype param overrides it.
const defaultHLType uint32 = 0x100

func parseHLType(s string) uint32 {
	if s == "" {
		return defaultHLType
	}
	if v, err := strconv.ParseUint(s, 0, 32); err == nil {
		return uint32(v)
	}
	return defaultHLType
}

func dialTUTK(host, uid string, hlType uint32, verbose bool) (*tutkTransport, error) {
	if verbose {
		fmt.Fprintf(os.Stderr, "[Wyze/tutk] dial %s uid=%s user=%s hltype=0x%x\n", host, uid, tutkCredUser, hlType)
	}
	conn, err := tutk.Dial(host, uid, tutkCredUser, tutkCredPass)
	if err != nil {
		return nil, fmt.Errorf("wyze: tutk dial failed: %w", err)
	}
	// Dial leaves its 5 s socket deadline, which would end the worker during
	// K-auth or probe. Command waits have their own timeouts.
	_ = conn.SetDeadline(time.Time{})
	if verbose {
		fmt.Fprintf(os.Stderr, "[Wyze/tutk] connected %s\n", conn.Version())
		fmt.Fprintf(os.Stderr, "[Wyze/tutk] AV login reply %x\n", conn.LoginReply())
	}
	return &tutkTransport{conn: conn, hlType: hlType, verbose: verbose}, nil
}

// AVClientStart is a no-op: tutk.Dial already performed the AV-login handshake.
func (t *tutkTransport) AVClientStart(time.Duration) error { return nil }

func (t *tutkTransport) WriteIOCtrl(payload []byte) error {
	return t.conn.WriteCommand(t.hlType, payload)
}

func (t *tutkTransport) WriteAndWaitIOCtrl(payload []byte, match func([]byte) bool, timeout time.Duration) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	// One reader at a time: replies are matched by content only, so two
	// waiters would take and drop each other's replies.
	t.ioctlOnce.Do(func() { t.ioctlSem = make(chan struct{}, 1) })
	select {
	case t.ioctlSem <- struct{}{}:
		defer func() { <-t.ioctlSem }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}

	t.conn.DiscardCommands()

	if cmdID, _, ok := tutk.ParseHL(payload); ok && t.verbose {
		fmt.Fprintf(os.Stderr, "[Wyze/tutk] -> ctrl_type=0x%x HL cmd=%d\n", t.hlType, cmdID)
	}
	if err := t.conn.WriteCommandContext(ctx, t.hlType, payload); err != nil {
		return nil, err
	}

	for {
		ctrlType, data, err := t.conn.ReadCommandContext(ctx)
		if err != nil {
			return nil, err
		}
		// Log every incoming ctrl_type to reveal what the camera uses for HL.
		if t.verbose {
			cmdID, _, _ := tutk.ParseHL(data)
			fmt.Fprintf(os.Stderr, "[Wyze/tutk] <- ctrl_type=0x%x len=%d HL cmd=%d\n", ctrlType, len(data), cmdID)
		}
		// ReadCommand strips the 4-byte ctrl_type, so data starts at the HL
		// header. match (Client.matchHL) finds 'HL' from offset 0.
		if match(data) {
			return data, nil
		}
	}
}

func (t *tutkTransport) AVRecvFrameData() (*tutk.Packet, error) {
	ctx := context.Background()
	if ns := t.recvDeadline.Load(); ns != 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithDeadline(ctx, time.Unix(0, ns))
		defer cancel()
	}
	hdr, payload, err := t.conn.ReadPacketContext(ctx)
	if errors.Is(err, context.DeadlineExceeded) {
		return nil, os.ErrDeadlineExceeded
	}
	if err != nil {
		return nil, err
	}

	// The session layer already reassembled the frame; hdr is the Wyze
	// FrameInfo trailer of 40 or 48 bytes.
	fi := tutk.ParseFrameInfoSize(hdr, len(hdr))
	if fi == nil || len(payload) == 0 {
		return nil, nil // skip uninterpretable frames
	}

	pkt := &tutk.Packet{
		Codec:      fi.CodecID,
		Payload:    payload,
		IsKeyframe: fi.IsKeyframe(),
		FrameNo:    fi.FrameNo,
	}

	if tutk.IsAudioCodec(fi.CodecID) {
		pkt.Channel = tutk.ChannelAudio
		pkt.SampleRate = fi.SampleRate()
		pkt.Channels = fi.Channels()
		accumUS := t.audioTS.update(fi.Timestamp)
		pkt.Timestamp = uint32(accumUS * uint64(pkt.SampleRate) / 1_000_000)
	} else {
		pkt.Channel = tutk.ChannelIVideo
		accumUS := t.videoTS.update(fi.Timestamp)
		pkt.Timestamp = uint32(accumUS * 90000 / 1_000_000)
	}

	return pkt, nil
}

// --- Backchannel: not yet supported over non-DTLS ---

func (t *tutkTransport) AVSendAudioData(byte, []byte, uint32, uint32, uint8) error {
	return fmt.Errorf("wyze: intercom not supported on non-DTLS cameras")
}
func (t *tutkTransport) AVServStart() error {
	return fmt.Errorf("wyze: intercom not supported on non-DTLS cameras")
}
func (t *tutkTransport) AVServStop() error        { return nil }
func (t *tutkTransport) IsBackchannelReady() bool { return false }
func (t *tutkTransport) HasTwoWayStreaming() bool { return false }

func (t *tutkTransport) RemoteAddr() net.Addr { return t.conn.RemoteAddr() }

// SetDeadline limits AVRecvFrameData to t2. The socket deadline is
// socketGrace later, so it ends the session only when the camera goes silent.
func (t *tutkTransport) SetDeadline(t2 time.Time) error {
	if t2.IsZero() {
		t.recvDeadline.Store(0)
		return t.conn.SetDeadline(t2)
	}
	t.recvDeadline.Store(t2.UnixNano())
	return t.conn.SetDeadline(t2.Add(socketGrace))
}

func (t *tutkTransport) Close() error {
	t.closeMu.Lock()
	defer t.closeMu.Unlock()
	if t.closed {
		return nil
	}
	t.closed = true
	return t.conn.Close()
}

// tsAccum reconstructs a monotonic microsecond clock from the camera's raw
// per-frame timestamp. It mirrors the tracker in pkg/tutk used by the DTLS
// FrameHandler; kept local to avoid exporting that internal type.
type tsAccum struct {
	lastRaw uint32
	accumUS uint64
	started bool
}

func (a *tsAccum) update(rawTS uint32) uint64 {
	if !a.started {
		a.started = true
		a.lastRaw = rawTS
		return 0
	}
	var delta uint32
	if rawTS >= a.lastRaw {
		delta = rawTS - a.lastRaw
	} else {
		delta = (1_000_000 - a.lastRaw) + rawTS
	}
	if delta > 5_000_000 {
		delta = 0 // implausible jump; see tsTracker note in pkg/tutk/frame.go
	}
	a.accumUS += uint64(delta)
	a.lastRaw = rawTS
	return a.accumUS
}
