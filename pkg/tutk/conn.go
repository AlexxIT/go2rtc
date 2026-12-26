package tutk

import (
	"context"
	"fmt"
	"io"
	"net"
	"os"
	"sync"
	"sync/atomic"
	"time"
)

func Dial(host, uid, username, password string) (*Conn, error) {
	addr, err := net.ResolveUDPAddr("udp", host)
	if err != nil {
		// Default port for listening incoming LAN connections.
		// Important. It's not using for real connection.
		addr = &net.UDPAddr{IP: net.ParseIP(host), Port: 32761}
	}

	udpConn, err := net.ListenUDP("udp", nil)
	if err != nil {
		return nil, err
	}

	c := &Conn{UDPConn: udpConn, addr: addr}

	sid := GenSessionID()

	_ = c.SetDeadline(time.Now().Add(5 * time.Second))

	if addr.Port != 10001 {
		err = c.connectDirect(uid, sid)
	} else {
		err = c.connectRemote(uid, sid)
	}
	if err != nil {
		_ = c.Close()
		return nil, err
	}

	// Both session types send the same login.
	c.session = NewSession16(c, sid)

	if err = c.clientStart(username, password); err != nil {
		_ = c.Close()
		return nil, err
	}

	if useSession25(c.ver[0], c.login) {
		c.session = NewSession25(c, sid)
	}

	go c.worker()

	return c, nil
}

// useSession25 picks the session from the login reply. clientStart sends an
// old login (0x0000) and a new one (0x0020). A camera that answers the new one
// (0x0021) uses the Session25 commands, also below version 25: TUTK/23 SDK
// 3.1.10 ignores Session16 commands.
func useSession25(ver byte, login []byte) bool {
	return ver >= 25 || len(login) > 29 && login[28] == 0 && login[29] == 0x21
}

type Conn struct {
	*net.UDPConn
	addr    *net.UDPAddr
	addrMu  sync.RWMutex // Read updates addr.Port while writers send
	session Session

	// sessMu guards session state (sequence counters, reassembly). The worker
	// holds it per message; callers hold it to build and send.
	sessMu sync.Mutex

	ver    []byte
	login  []byte // AV login reply
	err    error
	cmdMu  sync.Mutex
	cmdAck atomic.Pointer[func()]
}

// Read overwrite net.Conn
func (c *Conn) Read(buf []byte) (n int, err error) {
	for {
		var addr *net.UDPAddr
		if n, addr, err = c.UDPConn.ReadFromUDP(buf); err != nil {
			return 0, err
		}

		remote := c.remoteAddr()
		if !remote.IP.Equal(addr.IP) || n < 16 {
			continue // skip messages from another IP
		}

		if remote.Port != addr.Port {
			c.setRemote(remote.IP, addr.Port)
		}

		ReverseTransCodePartial(buf, buf[:n])
		//log.Printf("<- %x", buf[:n])
		return n, nil
	}
}

// Write overwrite net.Conn
func (c *Conn) Write(b []byte) (n int, err error) {
	//log.Printf("-> %x", b)
	return c.UDPConn.WriteToUDP(TransCodePartial(nil, b), c.remoteAddr())
}

// RemoteAddr overwrite net.Conn
func (c *Conn) RemoteAddr() net.Addr {
	return c.remoteAddr()
}

func (c *Conn) remoteAddr() *net.UDPAddr {
	c.addrMu.RLock()
	defer c.addrMu.RUnlock()
	addr := *c.addr
	return &addr
}

func (c *Conn) setRemote(ip net.IP, port int) {
	c.addrMu.Lock()
	c.addr.IP, c.addr.Port = ip, port
	c.addrMu.Unlock()
}

func (c *Conn) Protocol() string {
	return "tutk+udp"
}

func (c *Conn) Version() string {
	if len(c.ver) == 1 {
		return fmt.Sprintf("TUTK/%d", c.ver[0])
	}
	return fmt.Sprintf("TUTK/%d SDK %d.%d.%d.%d", c.ver[0], c.ver[1], c.ver[2], c.ver[3], c.ver[4])
}

// LoginReply returns the camera's AV login reply. Dial does not check its
// result code.
func (c *Conn) LoginReply() []byte {
	return c.login
}

func (c *Conn) ReadCommand() (ctrlType uint32, ctrlData []byte, err error) {
	return c.session.RecvIOCtrl(context.Background())
}

// ReadCommandContext is ReadCommand that returns ctx.Err() when ctx ends.
func (c *Conn) ReadCommandContext(ctx context.Context) (ctrlType uint32, ctrlData []byte, err error) {
	return c.session.RecvIOCtrl(ctx)
}

// DiscardCommands drops queued commands, so that a reply left by an earlier
// timed-out call cannot match the next request.
func (c *Conn) DiscardCommands() {
	c.session.DiscardIOCtrl()
}

func (c *Conn) WriteCommand(ctrlType uint32, ctrlData []byte) error {
	return c.WriteCommandContext(context.Background(), ctrlType, ctrlData)
}

// WriteCommandContext sends a command and waits for the camera ACK, with up
// to 5 tries one second apart. It returns ctx.Err() when ctx ends.
func (c *Conn) WriteCommandContext(ctx context.Context, ctrlType uint32, ctrlData []byte) error {
	c.cmdMu.Lock()
	defer c.cmdMu.Unlock()

	var repeat atomic.Int32
	repeat.Store(5)

	timeout := time.NewTicker(time.Second)
	defer timeout.Stop()

	ack := func() {
		repeat.Store(0)
		timeout.Reset(1)
	}
	c.cmdAck.Store(&ack)
	defer c.cmdAck.Store(nil)

	c.sessMu.Lock()
	buf := c.session.SendIOCtrl(ctrlType, ctrlData)
	c.sessMu.Unlock()

	for {
		c.sessMu.Lock()
		err := c.session.SessionWrite(0, buf)
		c.sessMu.Unlock()
		if err != nil {
			return err
		}

		select {
		case <-timeout.C:
		case <-ctx.Done():
			return ctx.Err()
		}

		r := repeat.Add(-1)
		if r < 0 {
			return nil
		}
		if r == 0 {
			return fmt.Errorf("%s: can't send command %d", "tutk", ctrlType)
		}
	}
}

func (c *Conn) ReadPacket() (hdr, payload []byte, err error) {
	return c.session.RecvFrameData(context.Background())
}

// ReadPacketContext is ReadPacket that returns ctx.Err() when ctx ends. The
// session stays open, unlike a socket deadline that ends the worker.
func (c *Conn) ReadPacketContext(ctx context.Context) (hdr, payload []byte, err error) {
	return c.session.RecvFrameData(ctx)
}

func (c *Conn) WritePacket(hdr, payload []byte) error {
	c.sessMu.Lock()
	defer c.sessMu.Unlock()
	buf := c.session.SendFrameData(hdr, payload)
	return c.session.SessionWrite(1, buf)
}

func (c *Conn) Error() error {
	if c.err != nil {
		return c.err
	}
	return io.EOF
}

func (c *Conn) worker() {
	defer c.session.Close()

	buf := make([]byte, 1200)

	for {
		n, err := c.Read(buf)
		if err != nil {
			c.err = fmt.Errorf("%s: %w", "tutk", err)
			return
		}

		c.sessMu.Lock()
		res := c.handleMsg(buf[:n])
		c.sessMu.Unlock()

		switch res {
		case msgUnknown:
			fmt.Fprintf(os.Stderr, "tutk: unknown msg: %x\n", buf[:n])
		case msgError:
			return
		case msgCommandAck:
			if ack := c.cmdAck.Load(); ack != nil {
				(*ack)()
			}
		}
	}
}

const (
	msgUnknown = iota
	msgError
	msgPing
	msgUnknownPing
	msgClientStart
	msgClientStart2
	msgClientStartAck2
	msgCommand
	msgCommandAck
	msgCounters
	msgMediaChunk
	msgMediaFrame
	msgMediaReorder
	msgMediaLost
	msgCh5

	msgUnknown0007 // time sync without data?
	msgUnknown0008 // time sync with data?
	msgUnknown0010
	msgUnknown0013
	msgUnknown0900
	msgUnknown0a08
	msgUnknownCh1c
	msgDafang0012
)

func (c *Conn) handleMsg(msg []byte) int {
	// off sample
	// 0   0402      tutk magic
	// 2   120a      tutk version (120a, 190a...)
	// 4   0800      msg size = len(b)-16
	// 6   0000      channel seq
	// 8   28041200  msg type
	// 14  0100      channel (not all msg)
	// 28  0700      msg data (not all msg)
	switch msg[8] {
	case 0x08:
		switch ch := msg[14]; ch {
		case 0, 1:
			return c.session.SessionRead(ch, msg[28:])
		case 5:
			if len(msg) == 48 {
				_, _ = c.Write(msgAckCh5(msg))
				return msgCh5
			}
		case 0x1c:
			return msgUnknownCh1c
		}
	case 0x18:
		return msgUnknownPing
	case 0x28:
		if len(msg) == 24 {
			_, _ = c.Write(msgAckPing(msg))
			return msgPing
		}
	}
	return msgUnknown
}

func msgAckPing(msg []byte) []byte {
	// <- [24] 0402120a 08000000 28041200 000000005b0d4202070aa8c0
	// -> [24] 04021a0a 08000000 27042100 000000005b0d4202070aa8c0
	msg[8] = 0x27
	msg[10] = 0x21
	return msg
}

func msgAckCh5(msg []byte) []byte {
	// <- [48] 0402190a 20000400 07042100 7ecc05000c0000007ecc93c456c2561f 5a97c2f101050000000000000000000000010000
	// -> [48] 0402190a 20000400 08041200 7ecc05000c0000007ecc93c456c2561f 5a97c2f141050000000000000000000000010000
	msg[8] = 0x07
	msg[10] = 0x21
	msg[32] = 0x41
	return msg
}
