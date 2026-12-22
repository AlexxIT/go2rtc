package reolink

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/AlexxIT/go2rtc/pkg/baichuan"
	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/pion/rtp"
)

const (
	talkIdleTimeout = 5 * time.Second
	talkTailWait    = 100 * time.Millisecond
	talkRetryDelay  = 5 * time.Second
	talkSilenceTail = 2 * time.Second
	talkMaxAhead    = 500 * time.Millisecond
	// Bound each packet independently of the camera's encoder block size.
	maxTalkPacketSamples = 4 * 8192
)

type talkSession interface {
	Format() baichuan.TalkFormat
	WriteBlock(context.Context, []byte) error
	Close(context.Context) error
}

type talkStarter func(context.Context) (talkSession, error)

type backchannel struct {
	producer        *Producer
	ctx             context.Context
	cancel          context.CancelFunc
	format          baichuan.TalkFormat
	allowDownsample bool
	start           talkStarter

	mu           sync.Mutex
	closed       bool
	talk         talkSession
	encoder      baichuan.ADPCMEncoder
	codec        core.Codec
	transcode    func([]byte) []int16
	interpolate  talkInterpolator
	lastSound    time.Time
	samples      []int16
	playingUntil time.Time
	idle         *time.Timer
	idleAt       time.Time
	retryAt      time.Time
	sender       *core.Sender
	senderCancel context.CancelFunc
}

func (p *Producer) AddTrack(media *core.Media, codec *core.Codec, track *core.Receiver) error {
	if p.talk == nil || media.Kind != core.KindAudio || media.Direction != core.DirectionSendonly ||
		!p.talk.supports(codec) {
		return fmt.Errorf("reolink: unsupported talkback track")
	}

	p.talkMu.Lock()
	defer p.talkMu.Unlock()
	if err := p.talk.ctx.Err(); err != nil {
		return err
	}
	if p.talk.sender != nil {
		p.talk.senderCancel()
		p.talk.sender.Close()
		p.talk.sender.Wait()
	}
	if err := p.talk.setCodec(codec); err != nil {
		return err
	}
	sender := core.NewSender(media, codec)
	ctx, cancel := context.WithCancel(p.talk.ctx)
	sender.Handler = func(packet *rtp.Packet) {
		_ = p.talk.Write(ctx, packet.Payload) // The backchannel owns failure cleanup and reporting.
	}
	sender.HandleRTP(track)
	p.talk.sender = sender
	p.talk.senderCancel = cancel
	p.Senders = []*core.Sender{sender}
	return nil
}

func talkCodecs(rate uint32, allowDownsample bool) []*core.Codec {
	codecs := make([]*core.Codec, 0, 4)
	for i, hz := range [...]uint32{rate, 16000, 8000} {
		if i != 0 && (hz == rate || !talkPCMRate(hz, rate, allowDownsample)) {
			continue
		}
		for _, name := range []string{core.CodecPCML, core.CodecPCM} {
			codecs = append(codecs, &core.Codec{Name: name, ClockRate: hz, Channels: 1, PayloadType: core.PayloadTypeRAW})
		}
	}
	return append(codecs,
		&core.Codec{Name: core.CodecPCMA, ClockRate: 8000, Channels: 1, PayloadType: 8},
		&core.Codec{Name: core.CodecPCMU, ClockRate: 8000, Channels: 1, PayloadType: 0})
}

func talkPCMRate(input, target uint32, allowDownsample bool) bool {
	return input == target || (input == 8000 || input == 16000) && (input < target || allowDownsample)
}

func (b *backchannel) supports(codec *core.Codec) bool {
	if codec.ClockRate == 0 || codec.Channels > 1 {
		return false
	}
	switch codec.Name {
	case core.CodecPCMA, core.CodecPCMU:
		return codec.ClockRate == 8000
	case core.CodecPCM, core.CodecPCML:
		return talkPCMRate(codec.ClockRate, b.format.SampleRate, b.allowDownsample)
	}
	return false
}

func (b *backchannel) setCodec(codec *core.Codec) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return fmt.Errorf("reolink: talkback closed")
	}
	b.codec = *codec
	b.reset()
	return nil
}

func (b *backchannel) reset() {
	targetRate := b.format.SampleRate
	if b.codec.ClockRate == 8000 && b.format.SampleRate == 16000 {
		targetRate = 8000
	}
	b.transcode = talkTranscode(&b.codec, targetRate)
	b.interpolate = talkInterpolator{}
	b.lastSound = time.Time{}
	b.encoder = baichuan.ADPCMEncoder{}
	b.samples = b.samples[:0]
}

func (b *backchannel) Write(ctx context.Context, payload []byte) (err error) {
	b.mu.Lock()
	defer func() {
		if err != nil && !b.closed && !errors.Is(err, ctx.Err()) && b.ctx.Err() == nil {
			b.failed(err)
		}
		b.mu.Unlock()
	}()
	if err = ctx.Err(); err != nil {
		return err
	}
	if b.closed {
		return fmt.Errorf("reolink: talkback closed")
	}
	if !b.retryAt.IsZero() {
		if time.Now().Before(b.retryAt) {
			return nil
		}
		b.retryAt = time.Time{}
	}
	inputSamples := uint64(len(payload))
	if b.codec.Name == core.CodecPCM || b.codec.Name == core.CodecPCML {
		if len(payload)&1 != 0 {
			return fmt.Errorf("reolink: talkback PCM payload has odd length %d", len(payload))
		}
		inputSamples /= 2
	}
	if inputSamples > maxTalkPacketSamples*uint64(b.codec.ClockRate)/uint64(b.format.SampleRate) {
		return fmt.Errorf("reolink: talkback packet exceeds sample limit")
	}
	quiet := talkQuiet(payload, b.codec.Name)
	if quiet && (b.talk == nil || time.Since(b.lastSound) >= talkSilenceTail) {
		return nil
	}
	if err := b.open(); err != nil {
		return err
	}
	if !quiet {
		b.lastSound = time.Now()
	}
	samples := b.transcode(payload)
	if b.codec.ClockRate == 8000 && b.format.SampleRate == 16000 {
		samples = b.interpolate.convert(samples)
	}
	blockSize := int(b.format.SamplesPerBlock)
	if cap(b.samples) < blockSize {
		b.samples = make([]int16, 0, blockSize)
	}
	for _, sample := range samples {
		b.samples = append(b.samples, sample)
		if len(b.samples) < blockSize {
			continue
		}
		if err = b.writeBlock(ctx); err != nil {
			return err
		}
	}
	b.armIdle()
	return nil
}

func (b *backchannel) armIdle() {
	b.idleAt = time.Now().Add(talkIdleTimeout)
	wait := talkIdleTimeout
	if len(b.samples) > 0 {
		wait = talkTailWait
	}
	if b.idle == nil {
		b.idle = time.AfterFunc(wait, b.closeIdle)
	} else {
		b.idle.Reset(wait)
	}
}

func (b *backchannel) writeBlock(ctx context.Context) error {
	duration := time.Duration(len(b.samples)) * time.Second / time.Duration(b.format.SampleRate)
	block, err := b.encoder.EncodeBlock(b.samples)
	b.samples = b.samples[:0]
	if err != nil {
		return err
	}
	// Leave room for this block. A block longer than the target plays on its own.
	if wait := time.Until(b.playingUntil.Add(-max(talkMaxAhead-duration, 0))); wait > 0 {
		timer := time.NewTimer(wait)
		defer timer.Stop()
		select {
		case <-timer.C:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	// Replacing the sender can interrupt the wait. The shared socket write belongs to the producer.
	if err := b.talk.WriteBlock(b.ctx, block); err != nil {
		return err
	}
	b.producer.send.Add(uint64(len(block)))
	if now := time.Now(); b.playingUntil.Before(now) {
		b.playingUntil = now
	}
	b.playingUntil = b.playingUntil.Add(duration)
	return nil
}

func (b *backchannel) open() error {
	if b.talk != nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(b.ctx, baichuan.DefaultTimeout)
	start := b.start
	if start == nil {
		start = b.producer.startTalk
	}
	talk, err := start(ctx)
	if err == nil {
		if format := talk.Format(); format != b.format {
			err = fmt.Errorf("reolink: talkback format changed from %+v to %+v", b.format, format)
		} else {
			b.talk = talk
			b.reset()
			// An accepted session holds the speaker before the first audio block.
			b.armIdle()
		}
	}
	cancel()
	if err != nil {
		var cleanup error
		if talk != nil {
			closeCtx, closeCancel := context.WithTimeout(b.ctx, baichuan.DefaultTimeout)
			cleanup = errors.Join(cleanup, talk.Close(closeCtx))
			closeCancel()
		}
		return fmt.Errorf("reolink: start talkback: %w", errors.Join(err, cleanup))
	}
	return nil
}

func (b *backchannel) closeIdle() {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed || b.talk == nil || b.ctx.Err() != nil {
		return
	}
	if len(b.samples) > 0 {
		if wait := time.Until(b.idleAt.Add(talkTailWait - talkIdleTimeout)); wait > 0 {
			b.idle.Reset(wait)
			return
		}
		if err := b.flushTail(); err != nil {
			if b.ctx.Err() == nil {
				b.failed(err)
			}
			return
		}
	}
	if wait := time.Until(b.idleAt); wait > 0 {
		b.idle.Reset(wait)
		return
	}
	err := b.closeSession(b.ctx, baichuan.DefaultTimeout)
	if err != nil && b.ctx.Err() == nil {
		b.failed(fmt.Errorf("reolink: stop idle talkback: %w", err))
	}
}

func (b *backchannel) flushTail() error {
	for _, sample := range b.samples {
		if sample < -talkQuietFloor || sample > talkQuietFloor {
			n := len(b.samples)
			b.samples = b.samples[:b.format.SamplesPerBlock]
			clear(b.samples[n:])
			return b.writeBlock(b.ctx)
		}
	}
	b.samples = b.samples[:0]
	return nil
}

// failed runs with mu held. A failed talk session does not own the preview lifetime.
func (b *backchannel) failed(err error) {
	err = errors.Join(err, b.closeSession(b.ctx, baichuan.DefaultTimeout))
	b.reset()
	b.retryAt = time.Now().Add(talkRetryDelay)
	if p := b.producer; p.camera != nil {
		p.camera.registry.log.Warn().Str("error_class", errorClass(err)).Str("camera", p.camera.remote).
			Uint8("channel", p.key.Channel).Msg("reolink talkback failed")
	}
}

func (b *backchannel) closeSession(ctx context.Context, timeout time.Duration) error {
	if b.talk == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	err := b.talk.Close(ctx)
	cancel()
	b.talk = nil
	b.playingUntil = time.Time{}
	b.reset()
	return err
}

func (b *backchannel) Close() error {
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return nil
	}
	b.closed = true
	if b.idle != nil {
		b.idle.Stop()
	}
	b.mu.Unlock()

	if b.sender != nil {
		b.senderCancel()
		b.sender.Close()
		b.sender.Wait()
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	timeout := baichuan.DefaultTimeout
	if b.ctx.Err() != nil {
		timeout = time.Second
	}
	return b.closeSession(context.WithoutCancel(b.ctx), timeout)
}
