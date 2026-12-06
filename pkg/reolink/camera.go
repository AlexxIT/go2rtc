package reolink

import (
	"context"
	"fmt"

	"github.com/AlexxIT/go2rtc/pkg/baichuan"
)

type ProfileKey struct {
	Channel uint8
	Stream  baichuan.Stream
}

type Camera struct {
	registry      *Registry
	key           cameraKey
	remote        string
	profiles      map[*Producer]struct{}
	shared        map[uint8]*sharedTCP
	epochs        map[ProfileKey]mediaEpoch
	refs          int
	generation    uint64
	mainSessions  int
	otherSessions int
}

type mediaEpoch struct {
	video     uint64
	audio     uint64
	audioRate uint32
	videoSet  bool
	audioSet  bool
	aac       aacSequence
}

type aacSequence struct {
	users  int
	next   uint16
	config uint16
	shared bool
	valid  bool
}

func (c *Camera) nextEpoch(key ProfileKey, now uint64, audio bool) mediaEpoch {
	epoch := c.epochs[key]
	if audio {
		if epoch.aac.users == 0 {
			epoch.aac.shared = false
		} else {
			epoch.aac.shared = true
			epoch.aac.valid = false
		}
		epoch.aac.users++
		c.epochs[key] = epoch
	}
	epoch.video = nextTimestampEpoch(now, epoch.video, epoch.videoSet)
	epoch.videoSet = true
	return epoch
}

func (c *Camera) recordEpoch(key ProfileKey, value mediaEpoch, audio, emitted bool) {
	previous := c.epochs[key]
	if value.videoSet && (!previous.videoSet || value.video > previous.video) {
		previous.video = value.video
		previous.videoSet = true
	}
	if value.audioSet && (!previous.audioSet || value.audio > rescaleTimestamp(previous.audio, previous.audioRate, value.audioRate)) {
		previous.audio = value.audio
		previous.audioRate = value.audioRate
		previous.audioSet = true
	}
	if audio {
		// Overlap remains ambiguous until every audio-intending session leaves.
		if !previous.aac.shared && emitted {
			previous.aac.next = value.aac.next
			previous.aac.config = value.aac.config
			previous.aac.valid = value.aac.valid
		}
		previous.aac.users--
	}
	c.epochs[key] = previous
}

func nextTimestampEpoch(now, previous uint64, set bool) uint64 {
	if set && now <= previous {
		return previous + 1
	}
	return now
}

// Split the product to avoid intermediate overflow for representable results.
func rescaleTimestamp(value uint64, oldRate, newRate uint32) uint64 {
	return value/uint64(oldRate)*uint64(newRate) + value%uint64(oldRate)*uint64(newRate)/uint64(oldRate)
}

func rescaleTimestampCeil(value uint64, oldRate, newRate uint32) uint64 {
	return value/uint64(oldRate)*uint64(newRate) +
		(value%uint64(oldRate)*uint64(newRate)+uint64(oldRate)-1)/uint64(oldRate)
}

func (c *Camera) Format(state fmt.State, _ rune) {
	_, _ = fmt.Fprintf(state, "reolink.Camera{Remote:%q}", c.remote)
}

func (c *Camera) addSession(stream baichuan.Stream) {
	if stream == baichuan.StreamMain {
		c.mainSessions++
		return
	}
	c.otherSessions++
}

func (c *Camera) removeSession(stream baichuan.Stream) {
	count := &c.otherSessions
	if stream == baichuan.StreamMain {
		count = &c.mainSessions
	}
	if *count == 0 {
		if c.registry != nil {
			c.registry.log.Error().Str("camera", c.remote).Str("profile", string(stream)).
				Msg("reolink session accounting underflow")
		}
		return
	}
	*count--
}

type sharedTCP struct {
	camera *Camera
	group  uint8
	config baichuan.Config
	used   map[ProfileKey]struct{}
	users  int
	ready  chan struct{}
	client *baichuan.Client
	err    error
}

// acquireTCP returns nil for sources that need a dedicated connection.
func (c *Camera) acquireTCP(ctx context.Context, s source) (*sharedTCP, error) {
	key := ProfileKey{Channel: s.channel, Stream: s.stream}
	group := s.sharedGroup
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		c.registry.mu.Lock()
		shared := c.shared[group]
		if shared != nil && shared.client != nil && shared.closing() {
			closed := shared.client.TransportClosed()
			select {
			case <-closed:
				delete(c.shared, group)
				shared = nil
			default:
				c.registry.mu.Unlock()
				select {
				case <-closed:
					continue
				case <-ctx.Done():
					return nil, ctx.Err()
				}
			}
		}
		if shared == nil {
			shared = &sharedTCP{
				camera: c, group: group, config: s.config, used: map[ProfileKey]struct{}{key: {}},
				users: 1, ready: make(chan struct{}),
			}
			if c.shared == nil {
				c.shared = make(map[uint8]*sharedTCP)
			}
			c.shared[group] = shared
			c.registry.mu.Unlock()
			return shared.connect(ctx)
		}
		// Media headers have no preview generation. Keep used keys reserved
		// until this socket closes, even after a successful stop acknowledgement.
		if _, used := shared.used[key]; used || shared.config != s.config {
			c.registry.mu.Unlock()
			return nil, nil
		}
		if shared.client != nil {
			shared.used[key] = struct{}{}
			shared.users++
			c.registry.mu.Unlock()
			return shared, nil
		}
		c.registry.mu.Unlock()
		select {
		case <-shared.ready:
			if shared.err != nil {
				return nil, shared.err
			}
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

func (s *sharedTCP) connect(ctx context.Context) (*sharedTCP, error) {
	c := s.camera
	client, err := loginBaichuan(ctx, c, s.config)
	c.registry.mu.Lock()
	s.client = client
	// A waiting profile can retry with its own live context if this caller
	// abandoned the login. Share camera failures with all waiters.
	if err != nil && !abandonedDial(ctx, err) {
		s.err = err
	}
	if err != nil && c.shared[s.group] == s {
		delete(c.shared, s.group)
	}
	close(s.ready)
	c.registry.mu.Unlock()
	if err != nil {
		return nil, err
	}
	return s, nil
}

func (s *sharedTCP) release() error {
	c := s.camera
	c.registry.mu.Lock()
	s.users--
	last := s.users == 0
	c.registry.mu.Unlock()
	if !last {
		return nil
	}
	err := s.client.Close()
	c.registry.mu.Lock()
	if c.shared[s.group] == s {
		delete(c.shared, s.group)
	}
	c.registry.mu.Unlock()
	return err
}

// closing is called with the registry lock held.
func (s *sharedTCP) closing() bool {
	if s.users == 0 {
		return true
	}
	select {
	case <-s.client.Done():
		return true
	default:
		return false
	}
}
