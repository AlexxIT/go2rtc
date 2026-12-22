package reolink

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/AlexxIT/go2rtc/pkg/baichuan"
	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/pion/rtp"
)

type fakeTalk struct {
	format   baichuan.TalkFormat
	blocks   chan []byte
	writeErr error
	writeFn  func(context.Context, []byte) error
	closeFn  func() error
	closes   int
}

func (t *fakeTalk) Format() baichuan.TalkFormat { return t.format }
func (t *fakeTalk) WriteBlock(ctx context.Context, block []byte) error {
	if t.writeFn != nil {
		return t.writeFn(ctx, block)
	}
	if t.writeErr != nil {
		return t.writeErr
	}
	t.blocks <- append([]byte(nil), block...)
	return nil
}
func (t *fakeTalk) Close(context.Context) error {
	t.closes++
	if t.closeFn != nil {
		return t.closeFn()
	}
	return nil
}

func newTestBackchannel(t *testing.T, format baichuan.TalkFormat, start talkStarter) *backchannel {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	p := &Producer{stopCtx: ctx, stopCancel: cancel}
	b := &backchannel{producer: p, ctx: ctx, cancel: cancel, format: format, start: start}
	p.talk = b
	t.Cleanup(func() {
		cancel()
		if err := b.Close(); err != nil {
			t.Error(err)
		}
	})
	return b
}

func addTalkTrack(t *testing.T, p *Producer, codec *core.Codec) *core.Receiver {
	t.Helper()
	media := &core.Media{Kind: core.KindAudio, Direction: core.DirectionSendonly, Codecs: []*core.Codec{codec}}
	track := core.NewReceiver(media, codec)
	t.Cleanup(track.Close)
	requireNoError(t, p.AddTrack(media, codec, track))
	return track
}

func TestBackchannelPacesQueuedAudio(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		format := baichuan.TalkFormat{SampleRate: 16000, SamplePrecision: 16, SamplesPerBlock: 1024}
		ready := make(chan struct{})
		talk := &fakeTalk{format: format, blocks: make(chan []byte, 40)}
		b := newTestBackchannel(t, format, func(ctx context.Context) (talkSession, error) {
			select {
			case <-ready:
				return talk, nil
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		})
		codec := &core.Codec{Name: core.CodecPCMU, ClockRate: 8000, Channels: 1}
		first := addTalkTrack(t, b.producer, codec)
		packet := &rtp.Packet{Payload: bytes.Repeat([]byte{0x80}, 160)}
		for range 100 {
			first.WriteRTP(packet)
		}
		synctest.Wait()
		close(ready)
		check := func(after time.Duration, want int) {
			t.Helper()
			time.Sleep(after)
			synctest.Wait()
			if got := len(talk.blocks); got != want {
				t.Fatalf("after advancing %v: got %d blocks, want %d", after, got, want)
			}
		}
		check(0, 7) // 448 ms at 64 ms per block.
		check(300*time.Millisecond, 12)
		before := time.Now()
		second := addTalkTrack(t, b.producer, codec)
		if elapsed := time.Since(before); elapsed != 0 {
			t.Fatalf("replacing the sender waited %v for stale audio", elapsed)
		}
		second.WriteRTP(&rtp.Packet{Payload: bytes.Repeat([]byte{0x80}, 512)})
		check(0, 12) // Replacement inherits the current lead.
		check(64*time.Millisecond, 13)
		second.WriteRTP(packet) // A final 20 ms of speech cannot fill a block.
		check(0, 13)
		check(talkTailWait, 14)
		check(talkIdleTimeout, 14)
	})
}

func TestBackchannelCloseUnblocksActiveWrite(t *testing.T) {
	format := baichuan.TalkFormat{SampleRate: 16000, SamplePrecision: 16, SamplesPerBlock: 4}
	started := make(chan struct{})
	talk := &fakeTalk{format: format, writeFn: func(ctx context.Context, _ []byte) error {
		close(started)
		<-ctx.Done()
		return ctx.Err()
	}}
	b := newTestBackchannel(t, format, nil)
	requireNoError(t, b.setCodec(&core.Codec{Name: core.CodecPCMA, ClockRate: 8000, Channels: 1}))
	b.talk = talk
	wrote := make(chan error, 1)
	go func() { wrote <- b.Write(b.producer.stopCtx, []byte{0xaa, 0xaa}) }()
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("talk write did not start")
	}
	b.producer.stopCancel()
	closed := make(chan error, 1)
	go func() { closed <- b.Close() }()
	select {
	case err := <-closed:
		requireNoError(t, err)
	case <-time.After(time.Second):
		t.Fatal("backchannel close did not unblock write")
	}
	select {
	case err := <-wrote:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("unexpected write result: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("talk write did not return")
	}
	if talk.closes != 1 {
		t.Fatalf("talk close count: %d", talk.closes)
	}
}

func TestProducerPreviewFailureCancelsTalk(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		format := baichuan.TalkFormat{SampleRate: 16000, SamplePrecision: 16, SamplesPerBlock: 4}
		opener := &fakeProfileOpener{talk: &format}
		p, _ := dialFakeWith(t, opener, "reolink://test@camera/main?options=refetch:false")
		defer p.Stop()
		input := opener.input(0)
		writing := make(chan struct{})
		talk := &fakeTalk{format: format, writeFn: func(ctx context.Context, _ []byte) error {
			close(writing)
			<-ctx.Done()
			return ctx.Err()
		}}
		input.startTalk = func(context.Context) (talkSession, error) { return talk, nil }
		tapReceiver(p.video, make(chan *rtp.Packet, 2))
		done := startTestProducer(p)
		track := addTalkTrack(t, p, &core.Codec{Name: core.CodecPCMA, ClockRate: 8000})
		track.WriteRTP(&rtp.Packet{Payload: []byte{0xaa, 0xaa}})
		<-writing
		fault := errors.New("preview loss")
		input.results <- inputResult{err: fault}
		if err := <-done; !errors.Is(err, fault) {
			t.Fatalf("lost preview error: %v", err)
		}
		if talk.closes != 1 || len(track.Senders()) != 0 || len(p.video.Senders()) == 0 {
			t.Fatal("failed preview must release the speaker and retain video for handoff")
		}
	})
}

func TestTalkCodecSupport(t *testing.T) {
	tests := []struct {
		name   string
		target uint32
		optIn  bool
		codec  core.Codec
		want   bool
	}{
		{"native", 22050, false, core.Codec{Name: core.CodecPCM, ClockRate: 22050, Channels: 1}, true},
		{"browser", 16000, false, core.Codec{Name: core.CodecPCMA, ClockRate: 8000}, true},
		{"native_8k", 8000, false, core.Codec{Name: core.CodecPCMU, ClockRate: 8000}, true},
		{"would_downsample", 8000, false, core.Codec{Name: core.CodecPCML, ClockRate: 16000}, false},
		{"explicit_downsample", 8000, true, core.Codec{Name: core.CodecPCML, ClockRate: 16000}, true},
		{"stereo", 16000, true, core.Codec{Name: core.CodecPCML, ClockRate: 16000, Channels: 2}, false},
		{"unadvertised", 16000, false, core.Codec{Name: core.CodecPCML, ClockRate: 44100}, false},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			b := newTestBackchannel(t, baichuan.TalkFormat{SampleRate: test.target}, nil)
			b.allowDownsample = test.optIn
			media := &core.Media{Kind: core.KindAudio, Direction: core.DirectionSendonly, Codecs: talkCodecs(test.target, test.optIn)}
			if (media.MatchCodec(&test.codec) != nil) != test.want {
				t.Fatalf("incorrect advertised codecs: %v", media)
			}
			track := core.NewReceiver(media, &test.codec)
			defer track.Close()
			if err := b.producer.AddTrack(media, &test.codec, track); (err == nil) != test.want {
				t.Fatalf("AddTrack: %v, want accepted=%v", err, test.want)
			}
		})
	}
}

func wantTalkOpen(t *testing.T, opened <-chan *fakeTalk) *fakeTalk {
	t.Helper()
	select {
	case talk := <-opened:
		return talk
	case <-time.After(time.Second):
		t.Fatal("talk session was not opened")
		return nil
	}
}

func wantBlock(t *testing.T, talk *fakeTalk, size int) {
	t.Helper()
	select {
	case block := <-talk.blocks:
		if len(block) != size {
			t.Fatalf("unexpected ADPCM block size: %d", len(block))
		}
	case <-time.After(time.Second):
		t.Fatal("talk block was not written")
	}
}

func TestTalkTranscodeSamples(t *testing.T) {
	codec := &core.Codec{Name: core.CodecPCML, ClockRate: 16000, Channels: 1}
	var payload []byte
	for _, sample := range []int16{0, 4000, 8000, 12000, 16000, 20000} {
		payload = binary.LittleEndian.AppendUint16(payload, uint16(sample))
	}
	// Each output covers four thirds of an input sample interval.
	want := []int16{1000, 6000, 11000, 17000}
	for split := 2; split < len(payload); split += 2 {
		convert := talkTranscode(codec, 12000)
		got := append(convert(payload[:split]), convert(payload[split:])...)
		if !slices.Equal(got, want) {
			t.Fatalf("split at sample %d: got %v, want %v", split/2, got, want)
		}
	}
}

func TestProducerTalkFailureKeepsPreview(t *testing.T) {
	format := baichuan.TalkFormat{SampleRate: 16000, SamplePrecision: 16, SamplesPerBlock: 4}
	opener := &fakeProfileOpener{talk: &format}
	p, _ := dialFakeWith(t, opener, "reolink://admin:secret@camera/main?options=talkrate:16000")
	defer p.Stop()
	input := opener.input(0)
	failed := make(chan struct{})
	talk := &fakeTalk{format: format,
		writeFn: func(context.Context, []byte) error { return errors.New("talk write failed") },
		closeFn: func() error { close(failed); return nil },
	}
	input.startTalk = func(context.Context) (talkSession, error) { return talk, nil }
	video := make(chan *rtp.Packet, 2)
	tapReceiver(p.video, video)
	startTestProducer(p)
	first := recvRTP(t, video, "probe video")
	track := addTalkTrack(t, p, &core.Codec{Name: core.CodecPCMA, ClockRate: 8000, Channels: 1})
	track.WriteRTP(&rtp.Packet{Payload: []byte{0xaa, 0xaa}})
	select {
	case <-failed:
	case <-time.After(time.Second):
		t.Fatal("failed talk session did not close")
	}
	input.queuePackets(testH264PFrame(1_050_000))
	resumed := recvRTP(t, video, "video after talk failure")
	if !timestampAfter(resumed.Timestamp, first.Timestamp) || input.closed.Load() {
		t.Fatal("talk failure interrupted the preview")
	}
}
