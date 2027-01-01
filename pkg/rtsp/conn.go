package rtsp

import (
	"bufio"
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"net/url"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/tcp"
	"github.com/pion/rtp"
)

type Conn struct {
	core.Connection
	core.Listener

	// public

	Backchannel bool
	Keepalive   int    // keepalive interval in seconds, 0 - auto, -1 - disabled
	Keyframe    string // how video tracks request keyframes
	Media       string
	NoPlay      bool // add the backchannel to the playing session with SETUP only, without PLAY
	PacketSize  uint16
	SessionName string
	Timeout     time.Duration
	Transport   string // custom transport support, ex. RTSP over WebSocket

	URL *url.URL

	// internal

	auth        *tcp.Auth
	backchannel *Conn // separate session for backchannel, added while playing
	conn        net.Conn
	keepalive   int
	mode        core.Mode
	playOK      atomic.Bool
	playErr     error
	reader      *bufio.Reader
	redirects   int
	responses   chan *tcp.Response // answers from Handle for roundTrip, closed when Handle stops, guarded by stateMu
	sequence    atomic.Int32
	session     string
	uri         string

	setupChannels map[*core.Media]byte // RTP channels negotiated by SETUP in this session

	state   atomic.Uint32
	stateMu sync.Mutex
	writeMu sync.Mutex

	udpConn []*net.UDPConn
	udpAddr []*net.UDPAddr

	keyframeNext atomic.Int64 // earliest time of the next RequestKeyframe
	keyframeChan atomic.Uint32
	keyframeSSRC atomic.Uint32
	firSeq       atomic.Uint32
}

const (
	ProtoRTSP      = "RTSP/1.0"
	MethodOptions  = "OPTIONS"
	MethodSetup    = "SETUP"
	MethodTeardown = "TEARDOWN"
	MethodDescribe = "DESCRIBE"
	MethodPlay     = "PLAY"
	MethodPause    = "PAUSE"
	MethodAnnounce = "ANNOUNCE"
	MethodRecord   = "RECORD"
)

type State byte

func (s State) String() string {
	switch s {
	case StateNone:
		return "NONE"
	case StateConn:
		return "CONN"
	case StateSetup:
		return MethodSetup
	case StatePlay:
		return MethodPlay
	}
	return strconv.Itoa(int(s))
}

const (
	StateNone = iota
	StateConn
	StateSetup
	StatePlay
)

// SetTimeout configures the streaming read timeout before Start.
func (c *Conn) SetTimeout(timeout time.Duration) {
	c.Timeout = timeout
}

func (c *Conn) Handle() (err error) {
	c.stateMu.Lock()
	conn := c.conn
	reader := c.reader
	mode := c.mode
	keepalive := c.keepalive
	receivers := c.Receivers
	udpConns := c.udpConn
	responses := make(chan *tcp.Response, 4)
	c.responses = responses
	c.stateMu.Unlock()

	// nobody reads the socket after this, so wake up roundTrip
	defer close(responses)

	var timeout time.Duration

	switch mode {
	case core.ModeActiveProducer:
		var keepaliveDT time.Duration

		switch {
		case c.Keepalive > 0:
			keepaliveDT = time.Duration(c.Keepalive) * time.Second
		case c.Keepalive < 0:
			// disabled: some servers break when they get a request while streaming
		case keepalive > 5:
			keepaliveDT = time.Duration(keepalive-5) * time.Second
		default:
			keepaliveDT = 25 * time.Second
		}

		if keepaliveDT > 0 {
			ctx, cancel := context.WithCancel(context.Background())
			go c.handleKeepalive(ctx, keepaliveDT)
			defer cancel()
		}

		if c.Timeout == 0 {
			// polling frames from remote RTSP Server (ex Camera)
			timeout = time.Second * 5

			if len(receivers) == 0 || c.Transport == "udp" {
				// if we only send audio to camera
				// https://github.com/AlexxIT/go2rtc/issues/659
				timeout += keepaliveDT
			}
		} else {
			timeout = c.Timeout
		}

	case core.ModePassiveProducer:
		// polling frames from remote RTSP Client (ex FFmpeg)
		if c.Timeout == 0 {
			timeout = time.Second * 15
		} else {
			timeout = c.Timeout
		}

	case core.ModePassiveConsumer:
		// pushing frames to remote RTSP Client (ex VLC)
		timeout = time.Second * 60

	default:
		return fmt.Errorf("wrong RTSP conn mode: %d", mode)
	}

	for i, udpConn := range udpConns {
		go c.handleUDPData(udpConn, byte(i))
	}

	if timeout <= 0 {
		_ = conn.SetReadDeadline(time.Time{})
	}

	for c.state.Load() != StateNone {
		if timeout > 0 {
			_ = conn.SetReadDeadline(time.Now().Add(timeout))
		}

		if err = c.handleTCPData(reader); err != nil {
			return
		}
	}

	return
}

func (c *Conn) handleKeepalive(ctx context.Context, d time.Duration) {
	ticker := time.NewTicker(d)
	for {
		select {
		case <-ticker.C:
			req := &tcp.Request{Method: MethodOptions, URL: c.URL}
			if err := c.WriteRequest(req); err != nil {
				return
			}
		case <-ctx.Done():
			return
		}
	}
}

func (c *Conn) handleUDPData(conn *net.UDPConn, channel byte) {
	// TODO: handle timeouts and drop TCP connection after any error

	for {
		// TP-Link Tapo camera has crazy 10000 bytes packet size
		buf := make([]byte, 10240)

		n, _, err := conn.ReadFromUDP(buf)
		if err != nil {
			return
		}

		if err = c.handleRawPacket(channel, buf[:n]); err != nil {
			return
		}
	}
}

func (c *Conn) handleTCPData(reader *bufio.Reader) error {
	// we can read:
	// 1. RTP interleaved: `$` + 1B channel number + 2B size
	// 2. RTSP response:   RTSP/1.0 200 OK
	// 3. RTSP request:    OPTIONS ...
	var buf4 []byte // `$` + 1B channel number + 2B size
	var err error

	buf4, err = reader.Peek(4)
	if err != nil {
		return err
	}

	var channel byte
	var size uint16

	if buf4[0] != '$' {
		switch string(buf4) {
		case "RTSP":
			var res *tcp.Response
			if res, err = tcp.ReadResponse(reader); err != nil {
				return err
			}
			c.Fire(res)
			// for playing backchannel only after OK response on play
			c.playOK.Store(true)
			// hand over the response to roundTrip
			select {
			case c.responses <- res:
			default:
			}
			return nil

		case "OPTI", "TEAR", "DESC", "SETU", "PLAY", "PAUS", "RECO", "ANNO", "GET_", "SET_":
			var req *tcp.Request
			if req, err = tcp.ReadRequest(reader); err != nil {
				return err
			}
			c.Fire(req)
			if req.Method == MethodOptions {
				res := &tcp.Response{Request: req}
				if err = c.WriteResponse(res); err != nil {
					return err
				}
			}
			return nil

		default:
			c.Fire("RTSP wrong input")

			for i := 0; ; i++ {
				// search next start symbol
				if _, err = reader.ReadBytes('$'); err != nil {
					return err
				}

				if channel, err = reader.ReadByte(); err != nil {
					return err
				}

				// TODO: better check maximum good channel ID
				if channel >= 20 {
					continue
				}

				buf4 = make([]byte, 2)
				if _, err = io.ReadFull(reader, buf4); err != nil {
					return err
				}

				// check if size good for RTP
				size = binary.BigEndian.Uint16(buf4)
				if size <= 1500 {
					break
				}

				// 10 tries to find good packet
				if i >= 10 {
					return fmt.Errorf("RTSP wrong input")
				}
			}
		}
	} else {
		// hope that the odd channels are always RTCP
		channel = buf4[1]

		// get data size
		size = binary.BigEndian.Uint16(buf4[2:])

		// skip 4 bytes from Peek
		if _, err = reader.Discard(4); err != nil {
			return err
		}
	}

	// init memory for data
	buf := make([]byte, size)
	if _, err = io.ReadFull(reader, buf); err != nil {
		return err
	}

	c.Recv += int(size)

	return c.handleRawPacket(channel, buf)
}

func (c *Conn) handleRawPacket(channel byte, buf []byte) error {
	if channel&1 == 0 {
		packet := &rtp.Packet{}
		if err := packet.Unmarshal(buf); err != nil {
			return err
		}
		if c.keyframeChan.Load() == uint32(channel) {
			c.keyframeSSRC.Store(packet.SSRC)
		}

		for _, receiver := range c.Receivers {
			if receiver.ID == channel {
				receiver.WriteRTP(packet)
				break
			}
		}
	} else {
		msg := &RTCP{Channel: channel}

		if err := msg.Header.Unmarshal(buf); err != nil {
			return nil
		}

		//var err error
		//msg.Packets, err = rtcp.Unmarshal(buf)
		//if err != nil {
		//	return nil
		//}

		c.Fire(msg)
	}

	return nil
}

func (c *Conn) WriteRequest(req *tcp.Request) error {
	if req.Proto == "" {
		req.Proto = ProtoRTSP
	}

	if req.Header == nil {
		req.Header = make(map[string][]string)
	}

	// important to send case sensitive CSeq
	// https://github.com/AlexxIT/go2rtc/issues/7
	// Keepalive writes requests too. Every request needs its own CSeq,
	// because roundTrip matches the response by it.
	req.Header["CSeq"] = []string{strconv.Itoa(int(c.sequence.Add(1)))}

	c.auth.Write(req)

	if c.session != "" {
		req.Header.Set("Session", c.session)
	}

	// ONVIF Streaming Specification 5.3.1 requires the backchannel tag in
	// requests that use this feature.
	if c.Backchannel {
		req.Header.Set("Require", "www.onvif.org/ver20/backchannel")
	}

	if req.Body != nil {
		val := strconv.Itoa(len(req.Body))
		req.Header.Set("Content-Length", val)
	}

	c.Fire(req)

	return c.write([]byte(req.String()))
}

func (c *Conn) ReadRequest() (*tcp.Request, error) {
	if err := c.conn.SetReadDeadline(time.Now().Add(core.ConnDeadline)); err != nil {
		return nil, err
	}
	return tcp.ReadRequest(c.reader)
}

func (c *Conn) WriteResponse(res *tcp.Response) error {
	if res.Proto == "" {
		res.Proto = ProtoRTSP
	}

	if res.Status == "" {
		res.Status = "200 OK"
	}

	if res.Header == nil {
		res.Header = make(map[string][]string)
	}

	if res.Request != nil && res.Request.Header != nil {
		seq := res.Request.Header.Get("CSeq")
		if seq != "" {
			res.Header["CSeq"] = []string{seq}
		}
	}

	if c.session != "" {
		if res.Request != nil && res.Request.Method == MethodSetup {
			res.Header.Set("Session", c.session+";timeout=60")
		} else {
			res.Header.Set("Session", c.session)
		}
	}

	if res.Body != nil {
		val := strconv.Itoa(len(res.Body))
		res.Header.Set("Content-Length", val)
	}

	c.Fire(res)

	return c.write([]byte(res.String()))
}

func (c *Conn) ReadResponse() (*tcp.Response, error) {
	return readResponse(c.conn, c.reader)
}

func readResponse(conn net.Conn, reader *bufio.Reader) (*tcp.Response, error) {
	if err := conn.SetReadDeadline(time.Now().Add(core.ConnDeadline)); err != nil {
		return nil, err
	}
	return tcp.ReadResponse(reader)
}

// write sends one whole RTSP message or interleaved RTP batch.
// A failed or short write leaves part of a message on the wire. Anything sent
// after it would be read by the peer as the missing tail and break its framing,
// so the connection is closed instead.
func (c *Conn) write(b []byte) error {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()

	err := c.conn.SetWriteDeadline(time.Now().Add(core.ConnDeadline))

	if err == nil {
		var n int
		n, err = c.conn.Write(b)
		if err == nil && n < len(b) {
			err = io.ErrShortWrite
		}
	}

	if err != nil {
		_ = c.conn.Close()
	}
	return err
}
