package unifi

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/creds"
	"github.com/pion/rtp"
)

const maxBodySize = 1 << 20

// Client streams microphone Opus RTP directly to a UniFi Protect camera's
// talkback session over UDP (pure Go, no FFmpeg).
type Client struct {
	core.Connection

	// OnSession is called (if non-nil) when a Protect talkback session opens.
	OnSession func(session *Session) `json:"-"`

	host     string
	cameraID string
	apiKey   string

	ctx    context.Context
	cancel context.CancelFunc

	packets chan micPacket
	sent    atomic.Int64

	mu sync.Mutex
}

func (c *Client) MarshalJSON() ([]byte, error) {
	c.mu.Lock()
	conn := c.Connection
	conn.Senders = append([]*core.Sender(nil), c.Senders...)
	c.mu.Unlock()
	conn.Send = int(c.sent.Load())
	return json.Marshal(&conn)
}

// clients - secure and insecure, without redirects, so X-API-KEY never goes to another host.
var clients = [2]*http.Client{newClient(false), newClient(true)}

func newClient(insecure bool) *http.Client {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.TLSClientConfig = &tls.Config{InsecureSkipVerify: insecure}
	return &http.Client{
		Transport: transport,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

// timeout - for each Protect API request.
var timeout = core.ConnDialTimeout

// retryDelay - minimum time of one failed talkback attempt.
var retryDelay = 5 * time.Second

// idleTimeout - close UDP socket after this much silence so the next talkburst
// refreshes POST /talkback-session cleanly.
var idleTimeout = 60 * time.Second

// switchTimeout - how long the active microphone must be silent before another
// connected microphone takes over the speaker.
var switchTimeout = 300 * time.Millisecond

type Session struct {
	URL          string `json:"url"`
	Codec        string `json:"codec"`
	SamplingRate int    `json:"samplingRate"`
}

func Dial(rawURL string) (*Client, error) {
	u, err := url.Parse(rawURL)
	if err != nil {
		return nil, err
	}

	cameraID := strings.TrimPrefix(u.Path, "/")
	apiKey := u.Query().Get("api_key")

	creds.AddSecret(apiKey)

	ctx, cancel := context.WithCancel(context.Background())
	c := &Client{
		Connection: core.Connection{
			ID:         core.NewID(),
			FormatName: "unifi",
			Protocol:   "http",
			RemoteAddr: u.Host,
			URL:        rawURL,
		},
		host:     u.Host,
		cameraID: cameraID,
		apiKey:   apiKey,
		ctx:      ctx,
		cancel:   cancel,
		packets:  make(chan micPacket, 64),
	}

	var camera struct {
		FeatureFlags struct {
			HasSpeaker bool `json:"hasSpeaker"`
		} `json:"featureFlags"`
	}
	if err = c.cameraRequest("GET", "", &camera); err != nil {
		cancel()
		return nil, err
	}

	if camera.FeatureFlags.HasSpeaker {
		// GET /cameras/{id} only exposes hasSpeaker; session codec/url come from
		// POST /talkback-session once speech starts. Per RFC 7587, Opus over RTP
		// always uses a 48 kHz RTP clock regardless of the camera's internal DAC rate.
		c.Medias = []*core.Media{
			{
				Kind:      core.KindAudio,
				Direction: core.DirectionSendonly,
				Codecs: []*core.Codec{
					{Name: core.CodecOpus, ClockRate: opusClockRate, Channels: 2},
					{Name: core.CodecOpus, ClockRate: opusClockRate},
				},
			},
		}
	}

	return c, nil
}

func (c *Client) GetTrack(*core.Media, *core.Codec) (*core.Receiver, error) {
	return nil, core.ErrCantGetTrack
}

// AddTrack attaches a microphone track. The talkback session is only opened
// once real RTP audio arrives, so passive viewing never activates the speaker.
// All attached tracks remain connected; Start arbitrates between concurrent
// speakers so disconnecting one client never drops another active caller.
func (c *Client) AddTrack(media *core.Media, _ *core.Codec, track *core.Receiver) error {
	c.mu.Lock()
	if c.ctx.Err() != nil {
		c.mu.Unlock()
		return c.ctx.Err()
	}

	trackID := core.NewID()
	sender := core.NewSender(media, track.Codec)
	sender.Handler = func(packet *rtp.Packet) {
		if len(packet.Payload) < minOpusVoiceBytes {
			return
		}
		payload := make([]byte, len(packet.Payload))
		copy(payload, packet.Payload)
		select {
		case c.packets <- micPacket{
			trackID:   trackID,
			ssrc:      packet.SSRC,
			timestamp: packet.Timestamp,
			payload:   payload,
		}:
		default:
		}
	}
	sender.HandleRTP(track)
	c.Senders = append(c.Senders, sender)
	c.mu.Unlock()
	return nil
}

func (c *Client) Start() error {
	fwd := newRTPForwarder()

	for {
		var first micPacket
		select {
		case first = <-c.packets:
		case <-c.ctx.Done():
			return nil
		}

		ts := time.Now()
		addr, err := c.openSession()
		if err != nil {
			c.waitRetry(ts)
			return err
		}

		udpAddr, err := net.ResolveUDPAddr("udp", addr)
		if err != nil {
			c.waitRetry(ts)
			return err
		}

		// Use an unconnected UDP socket so transient ICMP port-unreachable
		// errors (e.g. camera still opening its talkback port) don't abort streaming.
		network := "udp4"
		if udpAddr.IP.To4() == nil {
			network = "udp6"
		}
		conn, err := net.ListenPacket(network, "")
		if err != nil {
			c.waitRetry(ts)
			return err
		}

		// Drop stale packets queued while POST /talkback-session was in flight
		// so the camera receives live audio rather than a burst of old frames.
	drain:
		for {
			select {
			case next := <-c.packets:
				first = next
			default:
				break drain
			}
		}

		fwd.resetSession()
		err = c.forward(conn, udpAddr, fwd, first)
		_ = conn.Close()
		if err != nil {
			c.waitRetry(ts)
			return err
		}
		if c.ctx.Err() != nil {
			return nil
		}
	}
}

func (c *Client) forward(conn net.PacketConn, dst *net.UDPAddr, fwd *rtpForwarder, first micPacket) error {
	n, err := fwd.write(conn, dst, first)
	if err != nil {
		return err
	}
	c.sent.Add(int64(n))

	idle := time.NewTimer(idleTimeout)
	defer idle.Stop()

	for {
		select {
		case pkt := <-c.packets:
			n, err := fwd.write(conn, dst, pkt)
			if err != nil {
				return err
			}
			if n > 0 {
				c.sent.Add(int64(n))
				if !idle.Stop() {
					select {
					case <-idle.C:
					default:
					}
				}
				idle.Reset(idleTimeout)
			}
		case <-idle.C:
			return nil
		case <-c.ctx.Done():
			return nil
		}
	}
}

func (c *Client) openSession() (string, error) {
	var session Session
	if err := c.cameraRequest("POST", "/talkback-session", &session); err != nil {
		return "", err
	}
	if !strings.EqualFold(session.Codec, "opus") {
		return "", errors.New("unifi: unsupported talkback codec: " + session.Codec)
	}
	addr, err := TalkbackAddr(session.URL)
	if err != nil {
		return "", err
	}
	if c.OnSession != nil {
		c.OnSession(&session)
	}
	return addr, nil
}

func (c *Client) waitRetry(start time.Time) {
	d := retryDelay - time.Since(start)
	if d <= 0 {
		return
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-timer.C:
	case <-c.ctx.Done():
	}
}

func (c *Client) Stop() error {
	c.cancel()
	c.mu.Lock()
	err := c.Connection.Stop()
	c.Senders = nil
	c.mu.Unlock()
	return err
}

type Camera struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	Type         string `json:"type"`
	State        string `json:"state"`
	FeatureFlags struct {
		HasSpeaker bool `json:"hasSpeaker"`
	} `json:"featureFlags"`
}

// GetCameras lists cameras from the Protect integration API and returns
// the normalized controller host along with the camera list.
func GetCameras(ctx context.Context, rawHost, apiKey string) ([]Camera, string, error) {
	host, err := normalizeHost(rawHost)
	if err != nil {
		return nil, "", err
	}
	if apiKey == "" {
		return nil, "", errors.New("unifi: api_key required")
	}

	creds.AddSecret(apiKey)

	var cameras []Camera
	if err = apiRequest(ctx, host, apiKey, "GET", "/proxy/protect/integration/v1/cameras", &cameras); err != nil {
		return nil, "", err
	}
	return cameras, host, nil
}

func normalizeHost(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", errors.New("unifi: host required")
	}
	if ip := net.ParseIP(s); ip != nil && ip.To4() == nil {
		s = "[" + s + "]"
	}
	if !strings.Contains(s, "://") {
		s = "https://" + s
	}
	u, err := url.Parse(s)
	if err != nil || u.Host == "" || u.User != nil {
		return "", errors.New("unifi: invalid host")
	}
	return u.Host, nil
}

func (c *Client) cameraRequest(method, path string, v any) error {
	return apiRequest(c.ctx, c.host, c.apiKey, method, "/proxy/protect/integration/v1/cameras/"+url.PathEscape(c.cameraID)+path, v)
}

func apiRequest(parent context.Context, host, apiKey, method, path string, v any) error {
	ctx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()

	u := url.URL{
		Scheme: "https",
		Host:   host,
		Path:   path,
	}

	req, err := http.NewRequestWithContext(ctx, method, u.String(), nil)
	if err != nil {
		return err
	}
	req.Header.Set("X-API-KEY", apiKey)

	// same rule as xnet.DialContext: self-signed certificate is OK for an IP address
	hostname, _, _ := strings.Cut(u.Hostname(), "%")
	client := clients[0]
	if net.ParseIP(hostname) != nil {
		client = clients[1]
	}

	res, err := client.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()

	if res.StatusCode/100 != 2 {
		return errors.New("unifi: " + method + " " + u.Path + ": " + res.Status)
	}

	return json.NewDecoder(io.LimitReader(res.Body, maxBodySize)).Decode(v)
}
