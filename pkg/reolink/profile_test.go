package reolink

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/AlexxIT/go2rtc/pkg/baichuan"
	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/pion/rtp"
)

func tapReceiver(receiver *core.Receiver, packets chan<- *rtp.Packet) {
	(&core.Node{Input: func(packet *rtp.Packet) { packets <- packet }}).WithParent(&receiver.Node)
}

func recvRTP(t *testing.T, packets <-chan *rtp.Packet, what string) *rtp.Packet {
	t.Helper()
	select {
	case packet := <-packets:
		return packet
	case <-time.After(time.Second):
		t.Fatalf("%s did not receive an RTP packet", what)
		return nil
	}
}

type delayedDiscoveryInput struct {
	*fakeProfileInput
	started  chan struct{}
	canceled chan struct{}
	release  chan struct{}
}

func (i *delayedDiscoveryInput) Discover(ctx context.Context, _ uint8) discoverySnapshot {
	close(i.started)
	<-ctx.Done()
	close(i.canceled)
	<-i.release
	return discoverySnapshot{deviceStatus: discoveryStatus(ctx.Err())}
}

func TestProducerJoinsDiscoveryBeforeRetiringInput(t *testing.T) {
	input := &delayedDiscoveryInput{newFakeProfileInput(), make(chan struct{}), make(chan struct{}), make(chan struct{})}
	r := testRegistry(func(context.Context, *Camera, source) (profileInput, error) { return input, nil })
	p := dialTestProducer(t, r, "reolink://user:fixture@camera/main?backchannel=0")
	defer p.Stop()
	release := sync.OnceFunc(func() { close(input.release) })
	defer release()
	packets := make(chan *rtp.Packet, 8)
	tapReceiver(p.video, packets)
	startTestProducer(p)
	recvRTP(t, packets, "first video")
	if d := p.diagnostics(); d.DeviceInfo != "pending" || d.CapabilityInfo != "pending" {
		t.Fatalf("unexpected discovery status at first media: %+v", d)
	}
	select {
	case <-input.started:
	case <-time.After(time.Second):
		t.Fatal("discovery did not start")
	}
	input.results <- inputResult{err: io.ErrUnexpectedEOF}
	select {
	case <-input.canceled:
	case <-time.After(time.Second):
		t.Fatal("failed media did not cancel discovery")
	}
	if input.closed.Load() {
		t.Fatal("retired input while discovery was still using it")
	}
	release()
	select {
	case <-p.done:
	case <-time.After(time.Second):
		t.Fatal("failed producer did not finish after discovery returned")
	}
	if !input.aborted.Load() || p.diagnostics().DeviceInfo != "canceled" {
		t.Fatal("failed producer lost the discovery status or left the input open")
	}
}

func TestProducerDiagnosticsAreRedacted(t *testing.T) {
	opener := &fakeProfileOpener{discovery: discoverySnapshot{
		device: baichuan.DeviceInfo{
			Type: "E1 Zoom", Model: "E340", Hardware: "IPC_NT14", Firmware: "v3.2.0",
		},
		capabilities: baichuan.Capabilities{
			ObservedChannels: []uint8{0},
		},
		deviceStatus: "available", capabilityStatus: "available",
	}}
	producer, _ := dialFakeWith(t, opener, "reolink://sentinel-user:sentinel-pass@camera/main?backchannel=0")
	producer.Source = "reolink://sentinel-user:sentinel-pass@camera"
	producer.URL = producer.Source
	waitFor(t, func() bool { return producer.diagnostics().DeviceInfo == "available" })
	data, err := json.Marshal(producer)
	requireNoError(t, err)
	text := string(data)
	if strings.Contains(text, "sentinel-user") || strings.Contains(text, "sentinel-pass") {
		t.Fatalf("credentials exposed in diagnostics: %s", text)
	}
	for _, expected := range []string{
		`"remote_addr":"camera:9000"`, `"generation":1`, `"main_sessions":1`,
		`"profiles":1`, `"camera_type":"E1 Zoom"`,
		`"camera_model":"E340"`, `"hardware_version":"IPC_NT14"`,
		`"firmware_version":"v3.2.0"`, `"device_info_status":"available"`,
		`"capability_status":"available"`, `"observed_channels":[0]`,
		`"boundary_adjustments":0`, `"short_video_units":0`, `"video_resyncs":0`,
	} {
		if !strings.Contains(text, expected) {
			t.Fatalf("missing %s in diagnostics: %s", expected, text)
		}
	}
	opener.input(0).stats = baichuan.MediaStats{BoundaryAdjustments: 2, ShortVideoUnits: 3}
	producer.videoResyncs.Store(4)
	data, err = json.Marshal(producer)
	requireNoError(t, err)
	for _, expected := range []string{`"boundary_adjustments":2`, `"short_video_units":3`, `"video_resyncs":4`} {
		if !strings.Contains(string(data), expected) {
			t.Fatalf("missing %s in diagnostics: %s", expected, data)
		}
	}
	_ = producer.Stop()
	waitFor(t, opener.input(0).closed.Load)
}

func TestProducerReconnectUsesForwardTimestampEpoch(t *testing.T) {
	first, opener, registry := dialFake(t, "reolink://admin:secret@camera/main?backchannel=0")
	defer first.Stop()
	videoReceiver := first.Receivers[0]
	audioReceiver := first.Receivers[1]
	videoPackets := make(chan *rtp.Packet, 4)
	audioPackets := make(chan *rtp.Packet, 4)
	tapReceiver(videoReceiver, videoPackets)
	tapReceiver(audioReceiver, audioPackets)
	firstDone := startTestProducer(first)
	recvRTP(t, videoPackets, "probe video")
	recvRTP(t, audioPackets, "probe audio")
	opener.input(0).results <- inputResult{packet: testH264PFrame(1_050_000)}
	opener.input(0).results <- inputResult{packet: testAAC(1_050_000)}
	lastVideo := recvRTP(t, videoPackets, "video receiver").Timestamp
	lastAudio := recvRTP(t, audioPackets, "audio receiver")
	opener.input(0).results <- inputResult{err: io.ErrUnexpectedEOF}
	if err := <-firstDone; !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatalf("unexpected first terminal error: %v", err)
	}

	replacement := dialTestProducer(t, registry, "reolink://admin:secret@camera/main?backchannel=0")
	defer replacement.Stop()
	videoReceiver.Replace(replacement.Receivers[0])
	audioReceiver.Replace(replacement.Receivers[1])
	replacementDone := startTestProducer(replacement)
	nextVideo := recvRTP(t, videoPackets, "replacement video receiver").Timestamp
	nextAudio := recvRTP(t, audioPackets, "replacement audio receiver")
	if !timestampAfter(nextVideo, lastVideo) || !timestampAfter(nextAudio.Timestamp, lastAudio.Timestamp) {
		t.Fatalf("replacement timestamps did not advance: video=%d->%d audio=%d->%d",
			lastVideo, nextVideo, lastAudio.Timestamp, nextAudio.Timestamp)
	}
	if nextAudio.SequenceNumber != lastAudio.SequenceNumber+1 {
		t.Fatalf("replacement AAC sequence did not continue: %d->%d", lastAudio.SequenceNumber, nextAudio.SequenceNumber)
	}
	checkProducerStop(t, first)
	checkProducerStop(t, replacement)
	if err := <-replacementDone; !errors.Is(err, context.Canceled) {
		t.Fatalf("unexpected replacement terminal error: %v", err)
	}
}

func TestProducerTalkUsesProfileInputAndStopsBeforeProfile(t *testing.T) {
	format := baichuan.TalkFormat{SampleRate: 16000, SamplePrecision: 16, SamplesPerBlock: 4}
	opener := &fakeProfileOpener{talk: &format}
	producer, _ := dialFakeWith(t, opener, "reolink://admin:secret@camera/main?channel=2&backchannel=1")
	defer producer.Stop()
	input := opener.input(0)
	opened := make(chan *fakeTalk, 1)
	input.startTalk = func(context.Context) (talkSession, error) {
		talk := &fakeTalk{format: format, blocks: make(chan []byte, 1)}
		talk.closeFn = func() error {
			if producer.ctx.Err() != nil {
				return errors.New("profile canceled before talk stopped")
			}
			return nil
		}
		opened <- talk
		return talk, nil
	}
	codec := &core.Codec{Name: core.CodecPCMA, ClockRate: 8000, Channels: 1}
	track := addTalkTrack(t, producer, codec)
	track.WriteRTP(&rtp.Packet{Payload: []byte{0xaa, 0xaa}})
	first := wantTalkOpen(t, opened)
	wantBlock(t, first, format.BytesPerBlock())
	if input.starts.Load() != 1 || input.channel.Load() != 2 {
		t.Fatalf("talk did not use profile input: starts=%d channel=%d", input.starts.Load(), input.channel.Load())
	}
	checkProducerStop(t, producer)
	if first.closes != 1 || !input.closed.Load() {
		t.Fatalf("unexpected stop lifecycle: talk_closes=%d input_closed=%t", first.closes, input.closed.Load())
	}
}

func TestProfileTrackStallPolicy(t *testing.T) {
	for name, frozen := range map[string]bool{"audio only": false, "frozen video": true} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				p, opener, _ := dialFake(t, "reolink://admin:secret@camera/main?backchannel=0")
				defer p.Stop()
				p.trackCheckInterval = 10 * time.Millisecond
				p.trackStallTimeout = 100 * time.Millisecond
				if frozen {
					p.trackStallTimeout = 200 * time.Millisecond
				}
				done := startTestProducer(p)
				input := opener.input(0)
				for i := range 20 {
					select {
					case <-p.done:
						if i < 5 || p.audioSamples.Load() < 5*1024 || frozen && p.videoFrames.Load() < 5 {
							t.Fatal("profile stopped before sustained traffic")
						}
						if err := <-done; err == nil || !strings.Contains(err.Error(), "video track stalled") {
							t.Fatalf("unexpected stall error: %v", err)
						}
						if !input.aborted.Load() {
							t.Fatal("Start returned with the failed input open")
						}
						if frozen && (p.history == nil || p.history.count != refetchTail || p.history.step != 0 ||
							p.history.attempts.Load() != 0 || opener.count() != 1) {
							t.Fatal("frozen history reopened the camera")
						}
						return
					default:
					}
					input.queuePackets(testAAC(1_064_000 + uint32(i)*64_000))
					if frozen {
						input.queuePackets(testH264PFrame(1_000_000))
					}
					time.Sleep(20 * time.Millisecond)
				}
				t.Fatal("traffic masked video stall")
			})
		})
	}
}

func TestProducerResyncsAfterActiveMediaDiscontinuity(t *testing.T) {
	producer, opener, _ := dialFake(t, "reolink://admin:secret@camera/main?backchannel=0")
	t.Cleanup(func() { _ = producer.Stop() })
	done := startTestProducer(producer)
	waitFor(t, func() bool { return producer.videoFrames.Load() == 1 })
	input := opener.input(0)
	input.queuePackets(
		baichuan.MediaPacket{Kind: baichuan.MediaDiscontinuity}, testH264PFrame(1_050_000),
		testH264Keyframe(1_100_000), testH264PFrame(1_150_000),
	)
	input.results <- inputResult{err: io.ErrUnexpectedEOF}
	if err := <-done; !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatalf("unexpected terminal error: %v", err)
	}
	if frames := producer.videoFrames.Load(); frames != 3 {
		t.Fatalf("active discontinuity did not gate dependent P and recover I/P: frames=%d, want 3", frames)
	}
}
