package reolink

import (
	"context"
	"crypto/sha256"
	"errors"
	"sync/atomic"
	"time"

	"github.com/AlexxIT/go2rtc/pkg/baichuan"
	"github.com/rs/zerolog"
)

const (
	refetchSeconds = 25
	refetchTimeout = 8 * time.Second
	refetchTail    = 16
)

var errRefetchContinuity = errors.New("reolink: history could not establish media continuity")
var errRefetchOverlap = errors.New("reolink: history did not match the previous stream")
var errReadBeforeOverlap = errors.New("reolink: history read ended before matching overlap")

type refetchMark struct {
	digest [sha256.Size]byte
	value  uint32 // Video camera timestamp or AAC sample count.
	track  mediaTrack
}

// Keep the ordered tail of actual handoffs, never the media itself.
type refetchHistory struct {
	refetchMarks
	videoAt  time.Time
	raw      uint32
	step     uint32
	attempts atomic.Uint64
	resumes  atomic.Uint64
}

type refetchMarks struct {
	marks [refetchTail]refetchMark
	next  int
	count int
}

func (h *refetchMarks) add(mark refetchMark) {
	h.marks[h.next] = mark
	h.next = (h.next + 1) % len(h.marks)
	if h.count < len(h.marks) {
		h.count++
	}
}

func (h *refetchHistory) record(frame mediaFrame, raw uint32, kind baichuan.MediaKind) {
	payload := frame.packet.Payload
	if frame.track == trackVideo {
		if !h.videoAt.IsZero() {
			h.step = raw - h.raw
		}
		h.raw = raw
		h.videoAt = time.Now()
	} else {
		if kind != baichuan.MediaAAC {
			return
		}
		payload = payload[4:]
		raw = frame.samples
	}
	h.add(refetchMark{sha256.Sum256(payload), raw, frame.track})
}

func (h *refetchMarks) matches(other *refetchMarks) bool {
	if h.count != refetchTail || other.count != refetchTail {
		return false
	}
	for i := range h.marks {
		if h.marks[(h.next+i)%refetchTail] != other.marks[(other.next+i)%refetchTail] {
			return false
		}
	}
	return true
}

func (p *Producer) shouldRefetch(last time.Time, err error) bool {
	if err == nil || p.history == nil || p.ctx.Err() != nil || p.stopCtx.Err() != nil {
		return false
	}
	reason := ""
	video, audio := false, false
	for _, mark := range p.history.marks {
		video = video || mark.track == trackVideo
		audio = audio || mark.track == trackAudio
	}
	switch {
	case time.Since(last) < time.Minute:
		reason = "cooldown"
	case errors.Is(err, errAudioRateBelowExpected):
		reason = "audio_rate"
	case p.pipeline.aacGap != 0:
		reason = "aac_gap"
	case p.history.count != refetchTail || !video || (p.audio != nil && !audio):
		reason = "incomplete_history"
	case time.Since(p.history.videoAt) >= refetchSeconds*time.Second:
		reason = "expired_history"
	case errors.Is(err, errVideoTrackStalled) && p.history.step == 0:
		reason = "frozen_video"
	default:
		return true
	}
	p.refetchEvent(reason, err).Msg("reolink history refetch skipped")
	return false
}

func (p *Producer) refetch(old profileInput, cause error) (profileInput, error) {
	p.mu.Lock()
	if p.state != profileActive || p.stopCtx.Err() != nil {
		p.mu.Unlock()
		return old, cause
	}
	// Stop can still abort the owned input. Talk waits for a verified replacement.
	p.state = profileRecovering
	p.mu.Unlock()
	p.history.attempts.Add(1)
	// The original preview must release its camera slot before opening history.
	if err := old.Abort(); err != nil {
		p.refetchEvent("abort", err).Bool("resumed", false).Msg("reolink history refetch")
		return nil, cause
	}
	ctx, cancel := context.WithTimeoutCause(p.ctx, refetchTimeout, errSetupTimeout)
	defer cancel()
	stop := context.AfterFunc(p.stopCtx, cancel)
	defer stop()
	if p.stopCtx.Err() != nil {
		return nil, cause
	}
	s := *p.source
	s.preRecord = refetchSeconds
	input, err := p.open(ctx, p.camera, s)
	if err != nil {
		p.refetchEvent("open", err).Bool("resumed", false).Msg("reolink history refetch")
		return nil, cause
	}
	cadence := p.history.cadence()
	p.mu.Lock()
	if ctx.Err() != nil || p.stopCtx.Err() != nil {
		p.mu.Unlock()
		err = errors.Join(ctx.Err(), p.stopCtx.Err(), input.Abort())
		p.refetchEvent("open", err).Bool("resumed", false).Msg("reolink history refetch")
		return nil, cause
	}
	p.pendingInput = input
	p.mu.Unlock()
	probe, err := p.readHistory(ctx, input, cadence)
	p.mu.Lock()
	if err != nil || ctx.Err() != nil || p.stopCtx.Err() != nil {
		p.mu.Unlock()
		err = errors.Join(err, ctx.Err(), p.stopCtx.Err(), input.Abort())
		p.mu.Lock()
		p.pendingInput = nil
		p.mu.Unlock()
		stage := "read_after_overlap"
		switch {
		case errors.Is(err, errReadBeforeOverlap):
			stage = "read_before_overlap"
		case errors.Is(err, errRefetchOverlap):
			stage = "overlap"
		case errors.Is(err, errRefetchContinuity):
			stage = "continuity"
		}
		p.refetchEvent(stage, err).Bool("resumed", false).Msg("reolink history refetch")
		return nil, cause
	}
	input = &refetchInput{
		profileInput: input,
		packets:      probe.packets,
		raw:          p.history.raw,
		cadence:      cadence,
		pipeline:     mediaPipeline{videoCodec: p.pipeline.videoCodec, videoParams: p.pipeline.videoParams},
		releasedAt:   time.Now(),
	}
	p.input = input
	p.pendingInput = nil
	p.state = profileActive
	p.mu.Unlock()
	p.history.resumes.Add(1)
	p.refetchEvent("resume", nil).Bool("resumed", true).Msg("reolink history refetch")
	return input, nil
}

func (p *Producer) refetchEvent(reason string, err error) *zerolog.Event {
	return p.camera.registry.log.Info().Str("camera", p.camera.remote).
		Uint8("channel", p.key.Channel).Str("profile", string(p.key.Stream)).
		Uint64("generation", p.generation).Str("reason", reason).Str("error_class", errorClass(err))
}

func (p *Producer) historyMark(packet baichuan.MediaPacket) (mark refetchMark, marked, ignored bool) {
	switch packet.Kind {
	case baichuan.MediaAAC:
		payload, samples, err := audioPayload(packet, &p.pipeline.audioConfig)
		if err != nil {
			return refetchMark{}, false, false
		}
		return refetchMark{sha256.Sum256(payload), samples, trackAudio}, true, false
	case baichuan.MediaVideoI, baichuan.MediaVideoP:
		payload, info, err := p.pipeline.historyVideo(packet)
		if err != nil {
			return refetchMark{}, false, false
		}
		if !info.picture {
			return refetchMark{}, false, true
		}
		return refetchMark{sha256.Sum256(payload), packet.Timestamp, trackVideo}, true, false
	default:
		return refetchMark{}, false, false
	}
}

func (m *mediaPipeline) historyVideo(packet baichuan.MediaPacket) ([]byte, videoPayload, error) {
	if packet.ShortVideo || packet.Codec != m.videoCodec {
		return nil, videoPayload{}, errRefetchContinuity
	}
	payload := encodeOwnedToAVCC(packet.Codec, packet.Data)
	info, err := inspectVideoPayload(packet.Codec, payload)
	if err != nil || !m.admitVideo(packet, payload, info) {
		return payload, videoPayload{}, errRefetchContinuity
	}
	if packet.Kind == baichuan.MediaVideoI && info.fullParameters {
		params, err := videoParameterSignature(packet.Codec, payload, m.videoParams)
		if err != nil || params != m.videoParams {
			return payload, videoPayload{}, errRefetchContinuity
		}
	}
	return payload, info, nil
}

func (p *Producer) readHistory(ctx context.Context, input profileInput, cadence refetchCadence) (mediaProbe, error) {
	var candidate refetchMarks
	var replay mediaProbe
	trial := p.pipeline
	// Validate against a private snapshot without publishing tracks or counters.
	trial.medias, trial.videoMedia, trial.videoResyncs = nil, nil, nil
	trial.epoch = mediaEpoch{}
	anchored, video, audio := false, false, p.audio == nil
	var bytes int
	for i := 0; i < maxProbePackets; i++ {
		packet, err := input.Read(ctx)
		if err != nil {
			if !anchored {
				err = errors.Join(err, errReadBeforeOverlap)
			}
			return mediaProbe{}, err
		}
		if len(packet.Data) > maxProbeBytes-bytes {
			break
		}
		bytes += len(packet.Data)
		if packet.Kind == baichuan.MediaInfo {
			p.record(packet)
			continue
		}
		if !anchored {
			p.record(packet)
			mark, ok, ignored := p.historyMark(packet)
			if ok && p.acceptPacket(packet) {
				candidate.add(mark)
				anchored = p.history.matches(&candidate)
			} else if packet.Kind == baichuan.MediaDiscontinuity || !ignored && p.acceptPacket(packet) {
				candidate = refetchMarks{}
			}
			continue
		}
		if packet.Kind == baichuan.MediaDiscontinuity {
			break
		}
		if !p.acceptPacket(packet) {
			continue
		}
		frame, err := trial.refetchFrame(packet, &cadence)
		if err != nil {
			break
		}
		if !frame.valid() {
			continue
		}
		replay.packets = append(replay.packets, packet)
		video = video || frame.track == trackVideo
		audio = audio || frame.track == trackAudio
		if video && audio && trial.refetchAligned(&p.pipeline) {
			return replay, nil
		}
	}
	if !anchored {
		return mediaProbe{}, errRefetchOverlap
	}
	return mediaProbe{}, errRefetchContinuity
}

func (m *mediaPipeline) refetchFrame(packet baichuan.MediaPacket, cadence *refetchCadence) (mediaFrame, error) {
	raw := m.videoTS.last
	if packet.Kind == baichuan.MediaVideoI || packet.Kind == baichuan.MediaVideoP {
		// Trial conversion may change the slice in place. Replay owns the original.
		packet.Data = append([]byte(nil), packet.Data...)
	}
	frame, err := m.frame(packet)
	if err != nil {
		return mediaFrame{}, err
	}
	if frame.valid() && frame.track == trackVideo {
		if !cadence.advance(packet.Kind, packet.Timestamp-raw) {
			return mediaFrame{}, errRefetchContinuity
		}
	} else if !frame.valid() && !frame.ignored {
		return mediaFrame{}, errRefetchContinuity
	}
	return frame, nil
}

func (m *mediaPipeline) refetchAligned(before *mediaPipeline) bool {
	if m.audioKind != baichuan.MediaAAC || !m.sharedClock {
		return true
	}
	audio := rescaleTimestamp(m.audioTS-before.audioTS, m.audioRate, 90000)
	video := m.videoTS.value - before.videoTS.value
	return max(video, audio)-min(video, audio) <= 90000
}
