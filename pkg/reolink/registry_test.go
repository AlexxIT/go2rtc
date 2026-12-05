package reolink

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/AlexxIT/go2rtc/pkg/aac"
	"github.com/AlexxIT/go2rtc/pkg/baichuan"
	"github.com/rs/zerolog"
)

type inputResult struct {
	packet baichuan.MediaPacket
	err    error
}

type fakeProfileInput struct {
	results   chan inputResult
	done      chan struct{}
	once      sync.Once
	talk      baichuan.TalkFormat
	talkErr   error
	talks     atomic.Uint32
	probeRate atomic.Uint32
	startRate atomic.Uint32
	probeTalk func(context.Context) error
	inputErr  error
	startTalk talkStarter
	starts    atomic.Uint32
	channel   atomic.Uint32
	closed    atomic.Bool
	aborted   atomic.Bool
	closeErr  error
	discovery discoverySnapshot
	stats     baichuan.MediaStats
}

func newFakeProfileInput() *fakeProfileInput {
	i := newScriptedProfileInput(16, testH264Keyframe(1_000_000), testAAC(1_000_000))
	i.talkErr = &baichuan.UnsupportedTalkError{Reason: "test camera"}
	return i
}

func newScriptedProfileInput(capacity int, packets ...baichuan.MediaPacket) *fakeProfileInput {
	i := &fakeProfileInput{results: make(chan inputResult, capacity), done: make(chan struct{})}
	i.queuePackets(packets...)
	return i
}

func (i *fakeProfileInput) queuePackets(packets ...baichuan.MediaPacket) {
	for _, packet := range packets {
		i.results <- inputResult{packet: packet}
	}
}

func (i *fakeProfileInput) Read(ctx context.Context) (baichuan.MediaPacket, error) {
	select {
	case result := <-i.results:
		return result.packet, result.err
	case <-i.done:
		return baichuan.MediaPacket{}, context.Canceled
	case <-ctx.Done():
		return baichuan.MediaPacket{}, ctx.Err()
	}
}

func (i *fakeProfileInput) ProbeTalk(ctx context.Context, _ uint8, sampleRate uint32) (baichuan.TalkFormat, error) {
	i.probeRate.Store(sampleRate)
	i.talks.Add(1)
	if i.probeTalk != nil {
		return i.talk, i.probeTalk(ctx)
	}
	return i.talk, i.talkErr
}

func (i *fakeProfileInput) Err() error {
	return i.inputErr
}

func (i *fakeProfileInput) StartTalk(ctx context.Context, _ *Camera, s *source) (talkSession, error) {
	i.startRate.Store(s.talkRate)
	i.starts.Add(1)
	i.channel.Store(uint32(s.channel))
	if i.startTalk == nil {
		return nil, errors.New("test talk starter not configured")
	}
	return i.startTalk(ctx)
}

func (i *fakeProfileInput) Discover(context.Context, uint8) discoverySnapshot {
	return i.discovery
}

func (i *fakeProfileInput) Stats() baichuan.MediaStats {
	return i.stats
}

func (i *fakeProfileInput) Close() error {
	return i.close(false)
}

func (i *fakeProfileInput) Abort() error {
	return i.close(true)
}

func (i *fakeProfileInput) close(aborted bool) error {
	i.once.Do(func() {
		i.aborted.Store(aborted)
		i.closed.Store(true)
		close(i.done)
	})
	return i.closeErr
}

type fakeProfileOpener struct {
	mu        sync.Mutex
	inputs    []*fakeProfileInput
	talk      *baichuan.TalkFormat
	discovery discoverySnapshot
}

func (o *fakeProfileOpener) open(context.Context, *Camera, source) (profileInput, error) {
	input := newFakeProfileInput()
	if o.talk != nil {
		input.talk = *o.talk
		input.talkErr = nil
	}
	input.discovery = o.discovery
	o.mu.Lock()
	o.inputs = append(o.inputs, input)
	o.mu.Unlock()
	return input, nil
}

func (o *fakeProfileOpener) count() int {
	o.mu.Lock()
	defer o.mu.Unlock()
	return len(o.inputs)
}

func (o *fakeProfileOpener) input(index int) *fakeProfileInput {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.inputs[index]
}

func testRegistry(open profileOpener) *Registry {
	secret := sha256.Sum256([]byte("test registry secret"))
	return newRegistry(zerolog.Nop(), secret, open)
}

func testH264Keyframe(timestamp uint32) baichuan.MediaPacket {
	return baichuan.MediaPacket{
		Kind: baichuan.MediaVideoI, Codec: "H264", Timestamp: timestamp,
		Data: []byte{
			0, 0, 0, 1, 0x67, 0x64, 0, 0x29,
			0, 0, 0, 1, 0x68, 0,
			0, 0, 0, 1, 0x65, 0,
		},
	}
}

func testAAC(timestamp uint32) baichuan.MediaPacket {
	data := []byte{0xff, 0xf1, 0x60, 0x40, 0, 0, 0xfc, 1, 2, 3}
	aac.WriteADTSSize(data, uint16(len(data)))
	return baichuan.MediaPacket{Kind: baichuan.MediaAAC, Timestamp: timestamp, Data: data}
}

func testH264PFrame(timestamp uint32) baichuan.MediaPacket {
	return baichuan.MediaPacket{
		Kind: baichuan.MediaVideoP, Codec: "H264", Timestamp: timestamp,
		Data: []byte{0, 0, 0, 1, 0x41, 1, 2, 3},
	}
}

func waitFor(t *testing.T, condition func() bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for !condition() {
		if time.Now().After(deadline) {
			t.Fatal("condition did not become true")
		}
		time.Sleep(time.Millisecond)
	}
}

func TestRegistryKeepsConfiguredSourcesIndependent(t *testing.T) {
	opener := &fakeProfileOpener{}
	registry := testRegistry(opener.open)
	p1 := dialTestProducer(t, registry, "reolink://admin:secret@CAMERA.EXAMPLE./main?backchannel=0")
	p2 := dialTestProducer(t, registry, "reolink://admin:secret@camera.example:9000?stream=main&backchannel=0")
	if opener.count() != 2 || p1 == p2 || p1.camera != p2.camera {
		t.Fatalf("sources not isolated within one camera: opens=%d same_profile=%t same_camera=%t",
			opener.count(), p1 == p2, p1.camera == p2.camera)
	}
	if p1.Receivers[0] == p2.Receivers[0] {
		t.Fatal("configured sources shared a core receiver")
	}
	checkProducerStop(t, p1)
	if !opener.input(0).closed.Load() {
		t.Fatal("producer stop returned before its input closed")
	}
	if opener.input(1).closed.Load() {
		t.Fatal("one source closed another source")
	}
	checkProducerStop(t, p2)
	if !opener.input(1).closed.Load() {
		t.Fatal("second producer stop returned before its input closed")
	}
}

func TestRegistryIsolatesCredentials(t *testing.T) {
	opener := &fakeProfileOpener{}
	registry := testRegistry(opener.open)
	p1 := dialTestProducer(t, registry, "reolink://admin:first@camera/main?backchannel=0")
	p2 := dialTestProducer(t, registry, "reolink://admin:second@camera/main?backchannel=0")
	if opener.count() != 2 || p1.camera == p2.camera {
		t.Fatal("different credentials shared camera state")
	}
	_ = p1.Stop()
	_ = p2.Stop()
	waitFor(t, func() bool { return opener.input(0).closed.Load() && opener.input(1).closed.Load() })
}

func TestAggregateFormattingRedactsCredentials(t *testing.T) {
	source, err := parseURL("reolink://sentinel-user:sentinel-pass@camera/main?backchannel=0")
	requireNoError(t, err)
	opener := &fakeProfileOpener{}
	registry := testRegistry(opener.open)
	producer := dialTestProducer(t, registry, "reolink://sentinel-user:sentinel-pass@camera/main?backchannel=0")
	defer producer.Stop()

	for _, value := range []any{source, registry, producer.camera, producer} {
		for _, format := range []string{"%v", "%+v", "%#v", "%s", "%q"} {
			text := fmt.Sprintf(format, value)
			if strings.Contains(text, "sentinel-user") || strings.Contains(text, "sentinel-pass") {
				t.Fatalf("credentials exposed by %T with %s: %s", value, format, text)
			}
		}
	}
}

func dialTestProducer(t *testing.T, registry *Registry, source string) *Producer {
	t.Helper()
	producer, err := registry.Dial(source)
	requireNoError(t, err)
	return producer
}

func dialFake(t *testing.T, source string) (*Producer, *fakeProfileOpener, *Registry) {
	t.Helper()
	opener := &fakeProfileOpener{}
	producer, registry := dialFakeWith(t, opener, source)
	return producer, opener, registry
}

func dialFakeWith(t *testing.T, opener *fakeProfileOpener, source string) (*Producer, *Registry) {
	t.Helper()
	registry := testRegistry(opener.open)
	return dialTestProducer(t, registry, source), registry
}

func startTestProducer(p *Producer) chan error {
	done := make(chan error, 1)
	go func() { done <- p.Start() }()
	return done
}

func checkProducerStop(t *testing.T, p *Producer) {
	t.Helper()
	requireNoError(t, p.Stop())
}

func requireNoError(t testing.TB, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
