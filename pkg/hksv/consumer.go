// Author: Sergei "svk" Krashevich <svk@svk.su>
package hksv

import (
	"errors"
	"io"
	"sync"
	"time"

	"github.com/AlexxIT/go2rtc/pkg/aac"
	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/h264"
	"github.com/AlexxIT/go2rtc/pkg/h264/annexb"
	"github.com/AlexxIT/go2rtc/pkg/hap/hds"
	"github.com/AlexxIT/go2rtc/pkg/mp4"
	"github.com/pion/rtp"
	"github.com/rs/zerolog"
)

// HKSVConsumer implements core.Consumer, generates fMP4 and sends over HDS.
// It can be pre-started without an HDS session, buffering init data until activated.
type HKSVConsumer struct {
	core.Connection
	muxer    *mp4.Muxer
	stopOnce sync.Once
	stopErr  error
	mu       sync.Mutex
	done     chan struct{}
	log      zerolog.Logger

	// Set by Activate() when HDS session is available
	session  *hds.Session
	streamID int
	seqNum   int
	active   bool
	start    bool // waiting for first keyframe

	// GOP buffer - accumulate moof+mdat pairs, flush on next keyframe
	fragBuf      []byte
	prebuffer    time.Duration
	preroll      []bufferedGOP
	prerollBytes int
	output       chan []byte
	outputBytes  int
	endRecording func(start, now time.Time) bool // configured before the consumer is attached

	onSnapshotKeyframe func([]byte) // configured before attaching the consumer

	// Pre-built init segment (built when tracks connect)
	initData           []byte
	initErr            error
	initDone           chan struct{} // closed when init is ready
	tracksAdded        bool
	videoReady         bool
	videoSPS, videoPPS []byte
}

// NewHKSVConsumer creates a new HKSV consumer that muxes H264+AAC into fMP4
// and sends fragments over an HDS DataStream session.
func NewHKSVConsumer(log zerolog.Logger, stream string) *HKSVConsumer {
	// Every log line from a consumer is otherwise indistinguishable from the
	// other cameras', which makes fragments and init segments impossible to
	// attribute when several are recording at once.
	log = log.With().Str("stream", stream).Logger()

	medias := []*core.Media{
		{
			Kind:      core.KindVideo,
			Direction: core.DirectionSendonly,
			Codecs: []*core.Codec{
				{Name: core.CodecH264},
			},
		},
		{
			Kind:      core.KindAudio,
			Direction: core.DirectionSendonly,
			Codecs: []*core.Codec{
				{Name: core.CodecAAC},
			},
		},
	}
	return &HKSVConsumer{
		Connection: core.Connection{
			ID:         core.NewID(),
			FormatName: "hksv",
			Protocol:   "hds",
			Medias:     medias,
		},
		muxer:    &mp4.Muxer{},
		done:     make(chan struct{}),
		initDone: make(chan struct{}),
		log:      log,
	}
}

func (c *HKSVConsumer) AddTrack(media *core.Media, _ *core.Codec, track *core.Receiver) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.stopped() {
		return errors.New("hksv: consumer stopped")
	}
	// Reject late tracks after init segment is built (can't modify fMP4 header)
	select {
	case <-c.initDone:
		c.log.Debug().Str("codec", track.Codec.Name).Msg("[hksv] ignoring late track (init already built)")
		return nil
	default:
	}

	trackID := byte(len(c.Senders))

	c.log.Debug().Str("codec", track.Codec.Name).Uint8("trackID", trackID).Msg("[hksv] AddTrack")

	codec := track.Codec.Clone()
	handler := core.NewSender(media, track.Codec.Clone())

	switch track.Codec.Name {
	case core.CodecH264:
		sps, pps := h264.GetParameterSet(codec.FmtpLine)
		c.videoReady = len(sps) >= 5 && len(pps) >= 2 && sps[0]&31 == h264.NALUTypeSPS && pps[0]&31 == h264.NALUTypePPS && h264.DecodeSPS(sps) != nil
		handler.Handler = func(packet *rtp.Packet) {
			c.mu.Lock()
			if !c.videoReady {
				c.readVideoConfig(codec, packet.Payload)
			}
			if !c.videoReady || (!c.active && c.prebuffer == 0) {
				c.mu.Unlock()
				return
			}
			keyframe := h264.IsKeyframe(packet.Payload)
			if keyframe && c.onSnapshotKeyframe != nil && len(packet.Payload) <= 2<<20 {
				// DecodeAVCC returns a new buffer, independent of the RTP packet.
				c.onSnapshotKeyframe(annexb.DecodeAVCC(packet.Payload, true))
			}
			if !c.start {
				if !keyframe {
					c.mu.Unlock()
					return
				}
				c.start = true
				c.log.Debug().Int("payloadLen", len(packet.Payload)).Msg("[hksv] first keyframe")
			} else if keyframe && len(c.fragBuf) > 0 {
				// New keyframe = flush previous GOP as one mediaFragment
				c.flushFragment()
			}

			b := c.muxer.GetPayload(trackID, packet)
			c.appendPayload(b)
			c.mu.Unlock()
		}

		if track.Codec.IsRTP() {
			handler.Handler = h264.RTPDepay(track.Codec, handler.Handler)
		} else {
			handler.Handler = h264.RepairAVCC(track.Codec, handler.Handler)
		}

	case core.CodecAAC:
		handler.Handler = func(packet *rtp.Packet) {
			c.mu.Lock()
			if (!c.active && c.prebuffer == 0) || !c.start {
				c.mu.Unlock()
				return
			}

			b := c.muxer.GetPayload(trackID, packet)
			c.appendPayload(b)
			c.mu.Unlock()
		}

		if track.Codec.IsRTP() {
			handler.Handler = aac.RTPDepay(handler.Handler)
		}

	default:
		return nil // skip unsupported codecs
	}

	c.muxer.AddTrack(codec)
	handler.HandleRTP(track)
	c.Senders = append(c.Senders, handler)

	// Build init segment when all expected tracks are ready
	select {
	case <-c.initDone:
		// already built — ignore late tracks (init is immutable)
	default:
		if len(c.Senders) >= len(c.Medias) {
			c.buildInit()
		}
	}

	return nil
}

// readVideoConfig is called under c.mu. Some RTSP cameras omit sprop in SDP
// and announce the codec configuration only in the video access units.
func (c *HKSVConsumer) readVideoConfig(codec *core.Codec, avcc []byte) {
	for len(avcc) > 0 {
		n := annexb.AVCCNALUSize(avcc)
		if n <= 4 {
			break
		}
		nal := avcc[4:n]
		if len(nal) <= 1024 {
			switch nal[0] & 0x1f {
			case h264.NALUTypeSPS:
				c.videoSPS = append(c.videoSPS[:0], nal...)
			case h264.NALUTypePPS:
				c.videoPPS = append(c.videoPPS[:0], nal...)
			}
		}
		avcc = avcc[n:]
	}
	if len(c.videoPPS) < 2 || len(c.videoSPS) < 5 {
		return
	}
	sps := h264.DecodeSPS(c.videoSPS)
	if sps == nil || sps.Width() == 0 || sps.Height() == 0 {
		return
	}
	codec.FmtpLine = h264.GetFmtpLine(h264.JoinNALU(c.videoSPS, c.videoPPS))
	c.videoReady = true
	c.log.Debug().Uint16("width", sps.Width()).Uint16("height", sps.Height()).Msg("[hksv] learned H.264 configuration from video")
	if c.tracksAdded || len(c.Senders) >= len(c.Medias) {
		c.buildInit()
	}
}

// TracksAdded tells the consumer that a synchronous StreamProvider finished
// attaching tracks. Video-only sources can now build init without a timeout.
func (c *HKSVConsumer) TracksAdded() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.tracksAdded = true
	if c.stopped() || len(c.Senders) == 0 {
		return
	}
	select {
	case <-c.initDone:
	default:
		c.buildInit()
	}
}

// buildInit creates the init segment from currently connected tracks.
// Must only be called once (closes initDone).
func (c *HKSVConsumer) buildInit() {
	if !c.videoReady {
		return
	}
	initData, err := c.muxer.GetInit()
	c.initData = initData
	c.initErr = err
	close(c.initDone)
	if err != nil {
		c.log.Error().Err(err).Msg("[hksv] GetInit failed")
	} else {
		c.log.Debug().Int("initSize", len(initData)).Int("tracks", len(c.Senders)).Msg("[hksv] init segment ready")
	}
}

// Activate is called when the HDS session is ready (dataSend.open).
// It sends the pre-built init segment and starts streaming.
// waitInit blocks until the init segment is built, falling back to whatever
// tracks are connected after a timeout.
func (c *HKSVConsumer) waitInit() error {
	select {
	case <-c.initDone:
	case <-c.done:
		return errors.New("hksv: consumer stopped")
	case <-time.After(5 * time.Second):
		c.mu.Lock()
		defer c.mu.Unlock()
		// Build init with whatever tracks we have (audio may be missing)
		select {
		case <-c.initDone:
		default:
			if c.videoReady {
				c.log.Warn().Int("tracks", len(c.Senders)).Msg("[hksv] init timeout, building with available tracks")
				c.buildInit()
			} else {
				return errors.New("hksv: no valid H.264 parameter sets before init timeout")
			}
		}
	}

	return c.initErr
}

func (c *HKSVConsumer) Activate(session *hds.Session, streamID int) error {
	if err := c.waitInit(); err != nil {
		return err
	}

	c.log.Debug().Int("initSize", len(c.initData)).Msg("[hksv] sending init segment")

	if err := session.SendMediaInit(streamID, c.initData); err != nil {
		return err
	}

	c.log.Debug().Msg("[hksv] init segment sent OK")

	// Enable live streaming (seqNum=2 because init used seqNum=1)
	c.mu.Lock()
	c.session = session
	c.streamID = streamID
	c.seqNum = 2
	if c.stopped() {
		c.mu.Unlock()
		return errors.New("hksv: consumer stopped")
	}
	c.output = make(chan []byte, 24)
	for _, gop := range c.preroll {
		if time.Since(gop.end) <= c.prebuffer {
			c.output <- gop.data
			c.outputBytes += len(gop.data)
		}
	}
	c.preroll = nil
	c.prerollBytes = 0
	c.active = true
	c.mu.Unlock()
	go c.writeFragments(session, streamID)

	return nil
}

// flushFragment sends the accumulated GOP buffer as a single mediaFragment.
// Must be called while holding c.mu.
func (c *HKSVConsumer) flushFragment() {
	fragment := c.fragBuf
	if len(fragment) == 0 {
		return
	}
	c.fragBuf = nil

	if !c.active {
		c.bufferFragment(fragment, time.Now())
		return
	}
	if c.output != nil {
		if c.outputBytes+len(fragment) <= maxPrebufferBytes {
			select {
			case c.output <- fragment:
				c.outputBytes += len(fragment)
				return
			default:
			}
		}
		c.active = false
		c.prebuffer = 0
		_ = c.session.Close()
		return
	}
	if err := c.sendFragment(fragment); err != nil {
		c.active = false
		c.prebuffer = 0
		_ = c.session.Close()
	}
}

// The stream's packet handlers never wait for the hub to consume fragments.
func (c *HKSVConsumer) writeFragments(session *hds.Session, streamID int) {
	start := time.Now()
	for {
		if c.stopped() {
			return
		}
		select {
		case <-c.done:
			return
		case fragment := <-c.output:
			c.mu.Lock()
			sequence := c.seqNum
			c.mu.Unlock()
			final := c.endRecording != nil && c.endRecording(start, time.Now())
			var err error
			if final {
				c.mu.Lock()
				c.active = false
				c.prebuffer = 0
				c.mu.Unlock()
				err = session.SendFinalMediaFragment(streamID, fragment, sequence)
			} else {
				err = session.SendMediaFragment(streamID, fragment, sequence)
			}
			c.mu.Lock()
			c.outputBytes -= len(fragment)
			if err == nil {
				c.Send += len(fragment)
				c.seqNum++
			}
			c.mu.Unlock()
			if err != nil {
				c.log.Warn().Err(err).Int("sequence", sequence).Msg("[hksv] media fragment send failed")
				_ = session.Close()
				return
			}
			if sequence == 2 {
				c.log.Debug().Int("bytes", len(fragment)).Msg("[hksv] first media fragment sent")
			}
			if final {
				c.log.Debug().Int("sequence", sequence).Msg("[hksv] end of recording sent")
				timer := time.NewTimer(10 * time.Second)
				defer timer.Stop()
				select {
				case <-c.done:
				case <-timer.C:
					_ = session.Close()
				}
				return
			}
		}
	}
}

func (c *HKSVConsumer) sendFragment(fragment []byte) error {
	if err := c.session.SendMediaFragment(c.streamID, fragment, c.seqNum); err != nil {
		return err
	}
	c.Send += len(fragment)
	c.seqNum++
	return nil
}

type bufferedGOP struct {
	data []byte
	end  time.Time
}

const maxPrebufferBytes = 16 << 20

// Keep only complete keyframe-aligned GOPs. The separate current GOP is
// bounded by maxGOPBytes, and does not enter the ring until complete.
func (c *HKSVConsumer) bufferFragment(data []byte, now time.Time) {
	if c.prebuffer <= 0 || len(data) > maxPrebufferBytes {
		return
	}
	for len(c.preroll) > 0 && (now.Sub(c.preroll[0].end) > c.prebuffer ||
		c.prerollBytes+len(data) > maxPrebufferBytes || len(c.preroll) >= 24) {
		c.prerollBytes -= len(c.preroll[0].data)
		c.preroll[0] = bufferedGOP{}
		c.preroll = c.preroll[1:]
	}
	c.preroll = append(c.preroll, bufferedGOP{data, now})
	c.prerollBytes += len(data)
}

func (c *HKSVConsumer) stopped() bool {
	select {
	case <-c.done:
		return true
	default:
		return false
	}
}

// Limit a GOP even when the source stops supplying keyframes.
const maxGOPBytes = 8 << 20

// appendPayload requires mu. Drop the entire GOP and wait for a new IDR
// rather than deliver a truncated fragment to the controller.
func (c *HKSVConsumer) appendPayload(b []byte) {
	if len(b) > maxGOPBytes-len(c.fragBuf) {
		c.fragBuf = nil
		c.start = false
		return
	}
	c.fragBuf = append(c.fragBuf, b...)
}

func (c *HKSVConsumer) WriteTo(io.Writer) (int64, error) {
	<-c.done
	return 0, nil
}

func (c *HKSVConsumer) Stop() error {
	c.stopOnce.Do(func() {
		close(c.done)
		c.mu.Lock()
		c.active = false
		c.prebuffer = 0
		c.preroll = nil
		c.fragBuf = nil
		c.mu.Unlock()
		c.stopErr = c.Connection.Stop()
	})
	return c.stopErr
}

// Done returns a channel that is closed when the consumer is stopped.
func (c *HKSVConsumer) Done() <-chan struct{} {
	return c.done
}

func (c *HKSVConsumer) String() string {
	return "hksv consumer"
}
