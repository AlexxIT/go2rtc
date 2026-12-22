package baichuan

import (
	"bufio"
	"context"
	"crypto/fips140"
	"errors"
	"fmt"
	"io"
	"sync"
	"sync/atomic"
	"time"
)

var ErrPreviewOverflow = errors.New("baichuan: preview queue overflow")

var errLoginFIPS = errors.New("baichuan: login requires MD5, which is unavailable in FIPS 140-only mode")

type pendingKey struct {
	command  uint32
	sequence uint16
}

type pendingRequest struct {
	response chan message
	login    bool
	channel  uint8
	stream   uint8
}

type previewKey struct {
	channel uint8
	stream  uint8
}

// queryMutex lets a queued caller leave without canceling the active operation.
type queryMutex struct {
	once  sync.Once
	token chan struct{}
}

func (c *Client) lockQuery(ctx context.Context, mu *queryMutex) error {
	mu.once.Do(func() { mu.token = make(chan struct{}, 1) })
	select {
	case mu.token <- struct{}{}:
		return nil
	default:
	}
	select {
	case mu.token <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	case <-c.done:
		return c.Err()
	}
}

func (mu *queryMutex) Unlock() {
	<-mu.token
}

type Client struct {
	cfg  Config
	conn transport

	ctx             context.Context
	cancel          context.CancelFunc
	done            <-chan struct{}
	transportClosed chan struct{}
	wg              sync.WaitGroup

	closeOnce sync.Once
	errMu     sync.Mutex
	err       error
	closeErr  error

	cipherMu sync.RWMutex
	cipher   cipherState

	sendMu queryMutex
	reqMu  sync.Mutex
	seq    uint16
	reqs   map[pendingKey]pendingRequest

	previewMu    sync.RWMutex
	previews     map[previewKey]*Preview
	mediaPackets atomic.Uint64

	loginMu sync.Mutex
	logged  bool

	capabilityMu queryMutex
	capabilities map[uint8]Capabilities
	deviceMu     queryMutex
	device       DeviceInfo
	deviceKnown  bool

	readBuffers previewBuffers
}

func (c *Client) Format(state fmt.State, _ rune) {
	_, _ = fmt.Fprint(state, "baichuan.Client")
}

func Dial(ctx context.Context, cfg Config) (*Client, error) {
	cfg, err := cfg.normalized()
	if err != nil {
		return nil, err
	}
	if fips140.Enforced() {
		return nil, errLoginFIPS
	}
	var conn transport
	if cfg.uid != "" {
		var discovery *uidDiscovery
		discovery, err = discoverUID(ctx, cfg.uid, cfg.UIDLocalAddr, cfg.UIDBroadcastAddr, cfg.Timeout)
		if err == nil {
			conn, err = newUIDConn(discovery, cfg.Timeout)
		}
	} else {
		conn, err = dialTCP(ctx, cfg)
	}
	if err != nil {
		return nil, fmt.Errorf("baichuan: dial camera: %w", err)
	}
	return newClient(ctx, cfg, conn), nil
}

func newClient(ctx context.Context, cfg Config, conn transport) *Client {
	lifetime, cancel := context.WithCancel(context.WithoutCancel(ctx))
	c := &Client{
		cfg: cfg, conn: conn, ctx: lifetime, cancel: cancel, done: lifetime.Done(),
		transportClosed: make(chan struct{}),
		reqs:            make(map[pendingKey]pendingRequest), previews: make(map[previewKey]*Preview),
	}
	c.wg.Add(1)
	go c.readLoop()
	return c
}

// Done closes when client shutdown begins and Err is available.
func (c *Client) Done() <-chan struct{} {
	return c.done
}

// TransportClosed closes after the transport's Close returns, including on error.
func (c *Client) TransportClosed() <-chan struct{} {
	return c.transportClosed
}

func (c *Client) Err() error {
	c.errMu.Lock()
	defer c.errMu.Unlock()
	return c.err
}

func (c *Client) Close() error {
	c.shutdown(context.Canceled)
	// Login may add keepalive work; wait for it before waiting on the group.
	c.loginMu.Lock()
	c.loginMu.Unlock()
	c.wg.Wait()
	c.errMu.Lock()
	err := c.closeErr
	c.errMu.Unlock()
	return err
}

func (c *Client) shutdown(err error) {
	c.closeOnce.Do(func() {
		c.errMu.Lock()
		c.err = err
		c.errMu.Unlock()
		c.cancel()
		closeErr := c.conn.Close()
		c.errMu.Lock()
		c.closeErr = closeErr
		c.errMu.Unlock()
		close(c.transportClosed)
	})
}

func (c *Client) readLoop() {
	defer c.wg.Done()
	reader := io.Reader(c.conn)
	bufferTCP := c.cfg.uid == ""
	var readHeader [24]byte
	for {
		// Keep login and first media delivery on the direct path.
		if bufferTCP && c.mediaPackets.Load() != 0 {
			reader = bufio.NewReader(reader)
			bufferTCP = false
		}
		value, err := readFrameBuffered(reader, c.cfg.Limits, &readHeader, &c.readBuffers)
		if err != nil {
			if !errors.Is(err, io.EOF) || c.ctx.Err() == nil {
				c.shutdown(fmt.Errorf("baichuan: read message: %w", err))
			}
			return
		}

		key := pendingKey{command: value.header.Command, sequence: value.header.Sequence}
		pending := c.pending(key)
		candidate := pending
		// Live media can reuse a pending start's sequence on another route.
		if key.command == commandPreview && (pending.channel != value.header.Channel || pending.stream != value.header.Stream) {
			pending = pendingRequest{}
		}
		if key.command == commandLogin && pending.response == nil {
			continue
		}
		state := c.cipherState(value.header, pending)
		preview := c.getPreview(value.header)
		binaryHint := value.header.Command == commandPreview && pending.response == nil && preview != nil && responseError(value.header) == nil
		msg, err := decodeFrame(value, state, binaryHint)
		if err != nil {
			c.shutdown(fmt.Errorf("baichuan: decode message: %w", err))
			return
		}
		// Accept zeroed routes only for nonbinary errors matching command and
		// sequence; successful or binary replies must match the request's route.
		if key.command == commandPreview && value.header.Channel == 0 && value.header.Stream == 0 &&
			!msg.binary && responseError(msg.header) != nil {
			pending = candidate
		}
		if msg.binary && preview != nil && value.header.Command == commandPreview && previewBufferClass(len(value.body)) != 0 {
			msg.recycleBody = value.body
		}
		if pending.response != nil && (!msg.binary || key.command == commandPreview && preview != nil) {
			// complete also gives the request caller slices of this body.
			msg.recycleBody = nil
			if err = c.complete(key, pending, msg, state); err != nil {
				c.shutdown(err)
				return
			}
		}
		if msg.binary && msg.header.Command == commandPreview && preview != nil && responseError(msg.header) == nil {
			preview.deliver(msg)
		}
	}
}

func (c *Client) cipherState(h header, pending pendingRequest) cipherState {
	c.cipherMu.RLock()
	state := c.cipher
	c.cipherMu.RUnlock()
	if h.Command != commandLogin || pending.response == nil {
		return state
	}
	if !pending.login {
		state = cipherState{}
	}
	if mode, ok := negotiatedEncryption(h.ResponseCode); ok {
		state.mode = mode
		state.sessionMode = mode
		if h.ResponseCode == 0xdd12 {
			// Authentication remains BC; subsequent control uses AES.
			state.sessionMode = encryptionAES
		}
	}
	return state
}

func (c *Client) pending(key pendingKey) pendingRequest {
	c.reqMu.Lock()
	defer c.reqMu.Unlock()
	return c.reqs[key]
}

func (c *Client) roundTrip(ctx context.Context, req request) (message, error) {
	return c.roundTripWithCancel(ctx, req, nil)
}

// afterSendCanceled handles a request that was written but has no reply when its caller stops waiting.
func (c *Client) roundTripWithCancel(ctx context.Context, req request, afterSendCanceled func(<-chan message)) (message, error) {
	ctx, cancel := context.WithTimeout(ctx, c.cfg.Timeout)
	defer cancel()
	key, pending, err := c.reserve(req)
	if err != nil {
		return message{}, err
	}
	defer c.release(key, pending)
	ch := pending.response
	req.sequence = key.sequence

	if err = c.sendRequest(ctx, req); err != nil {
		return message{}, err
	}
	if req.replyTimeout > 0 {
		ctx, cancel = context.WithTimeout(ctx, req.replyTimeout)
		defer cancel()
	}

	select {
	case msg := <-ch:
		return checkedResponse(msg)
	case <-ctx.Done():
		select {
		case msg := <-ch:
			return checkedResponse(msg)
		default:
		}
		if afterSendCanceled != nil {
			afterSendCanceled(ch)
		}
		return message{}, ctx.Err()
	case <-c.done:
		select {
		case msg := <-ch:
			return checkedResponse(msg)
		default:
			return message{}, c.Err()
		}
	}
}

func checkedResponse(msg message) (message, error) {
	if err := responseError(msg.header); err != nil {
		return message{}, err
	}
	return msg, nil
}

func (c *Client) writeRequest(ctx context.Context, req request) error {
	c.reqMu.Lock()
	req.sequence = c.nextRequestKeyLocked(req.command).sequence
	c.reqMu.Unlock()
	return c.sendRequest(ctx, req)
}

func (c *Client) sendRequest(ctx context.Context, req request) error {
	c.cipherMu.RLock()
	state := c.cipher
	c.cipherMu.RUnlock()
	packet, err := encodeRequest(req, c.cfg.Limits, state)
	if err != nil {
		return err
	}
	if err = c.lockQuery(ctx, &c.sendMu); err != nil {
		return err
	}
	if err = ctx.Err(); err != nil {
		c.sendMu.Unlock()
		return err
	}
	err = writeFull(ctx, c.conn, c.cfg.Timeout, packet)
	c.sendMu.Unlock()
	if err != nil {
		err = fmt.Errorf("baichuan: write command %d: %w", req.command, err)
		// Peer-close reads have a finite contiguous prefix. Let readLoop drain
		// it; Close and every other write failure still stop immediately.
		if !errors.Is(err, errUIDPeerClosed) {
			c.shutdown(err)
		}
	}
	return err
}

// MaxPending is smaller than the sequence space. Caller holds reqMu.
func (c *Client) nextRequestKeyLocked(command uint32) pendingKey {
	for {
		key := pendingKey{command: command, sequence: c.seq}
		c.seq++
		if _, ok := c.reqs[key]; !ok {
			return key
		}
	}
}

func (c *Client) reserve(req request) (pendingKey, pendingRequest, error) {
	c.reqMu.Lock()
	defer c.reqMu.Unlock()
	if len(c.reqs) >= c.cfg.Limits.MaxPending {
		return pendingKey{}, pendingRequest{}, fmt.Errorf("baichuan: pending request limit reached")
	}
	key := c.nextRequestKeyLocked(req.command)
	pending := pendingRequest{
		response: make(chan message, 1), login: req.command == commandLogin && req.class != classLegacy,
		channel: req.channel, stream: req.stream,
	}
	c.reqs[key] = pending
	return key, pending, nil
}

func (c *Client) release(key pendingKey, pending pendingRequest) {
	c.reqMu.Lock()
	if c.reqs[key].response == pending.response {
		delete(c.reqs, key)
	}
	c.reqMu.Unlock()
}

func (c *Client) complete(key pendingKey, pending pendingRequest, msg message, state cipherState) error {
	c.reqMu.Lock()
	defer c.reqMu.Unlock()
	if c.reqs[key].response != pending.response {
		return nil
	}
	delete(c.reqs, key)
	if key.command == commandLogin && responseError(msg.header) == nil {
		if pending.login {
			state.mode = state.sessionMode
		}
		c.cipherMu.Lock()
		c.cipher = state
		c.cipherMu.Unlock()
	}
	select {
	case pending.response <- msg:
		return nil
	default:
		return fmt.Errorf("baichuan: duplicate response for command %d sequence %d", key.command, key.sequence)
	}
}

func (c *Client) Login(ctx context.Context) error {
	if fips140.Enforced() {
		return errLoginFIPS
	}
	c.loginMu.Lock()
	defer c.loginMu.Unlock()
	if c.logged {
		return nil
	}

	nonceMessage, err := c.roundTrip(ctx, request{command: commandLogin, class: classLegacy, forceBC: true})
	if err != nil {
		return fmt.Errorf("baichuan: request login nonce: %w", err)
	}
	nonce, err := parseNonce(nonceMessage.payload)
	if err != nil {
		return fmt.Errorf("baichuan: parse login nonce: %w", err)
	}
	c.cipherMu.Lock()
	c.cipher.setAESKey(deriveAESKey(nonce, c.cfg.password))
	c.cipherMu.Unlock()

	body, err := buildLogin(c.cfg.username, c.cfg.password, nonce)
	if err != nil {
		return fmt.Errorf("baichuan: build login: %w", err)
	}
	mode, _ := negotiatedEncryption(nonceMessage.header.ResponseCode)
	if _, err = c.roundTrip(ctx, request{
		command: commandLogin, class: classOffset, payload: body, forceBC: mode == encryptionAES,
	}); err != nil {
		return fmt.Errorf("baichuan: login: %w", err)
	}
	c.logged = true
	// Active UID sessions maintain liveness with transport data and ACKs. The
	// request/response ping is TCP-only and can fill a UID send window on
	// firmware that doesn't answer it.
	if _, ok := c.conn.(*uidConn); ok {
		return nil
	}
	c.wg.Add(1)
	go c.keepAlive()
	return nil
}

func (c *Client) keepAlive() {
	defer c.wg.Done()
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	failures := 0
	lastPackets := c.mediaPackets.Load()
	for {
		select {
		case <-ticker.C:
			if c.keepAliveStep(&failures, &lastPackets) {
				return
			}
		case <-c.done:
			return
		}
	}
}

func (c *Client) keepAliveStep(failures *int, lastPackets *uint64) bool {
	ctx, cancel := context.WithTimeout(c.ctx, 4*time.Second)
	_, err := c.roundTrip(ctx, request{command: commandPing, class: classOffset})
	cancel()
	packets := c.mediaPackets.Load()
	if err == nil {
		*failures = 0
	} else if errors.Is(err, context.DeadlineExceeded) && packets != *lastPackets {
		*failures = 0
	} else {
		*failures++
	}
	*lastPackets = packets
	if *failures == 3 {
		c.shutdown(fmt.Errorf("baichuan: keepalive failed: %w", err))
		return true
	}
	return false
}
