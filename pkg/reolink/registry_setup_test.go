package reolink

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/AlexxIT/go2rtc/pkg/baichuan"
	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/pion/rtp"
	"github.com/rs/zerolog"
)

func TestRegistrySetupFailureReleasesSession(t *testing.T) {
	for _, stage := range []string{"open", "probe"} {
		t.Run(stage, func(t *testing.T) {
			cause, closeErr := errors.New("setup failure"), errors.New("abort failure")
			var camera *Camera
			input := newScriptedProfileInput(2, testH264Keyframe(1_000_000))
			input.closeErr = closeErr
			input.results <- inputResult{err: cause}
			registry := testRegistry(func(_ context.Context, c *Camera, _ source) (profileInput, error) {
				camera = c
				if stage == "open" {
					return nil, cause
				}
				return input, nil
			})
			started := time.Now()
			if _, err := registry.Dial("reolink://u:p@camera/main?backchannel=0"); !errors.Is(err, cause) {
				t.Fatalf("lost setup cause: %v", err)
			}
			if elapsed := time.Since(started); stage == "open" && elapsed < profileRetryDelay {
				t.Fatalf("failed open returned after %s, want at least %s", elapsed, profileRetryDelay)
			}
			if stage == "probe" && !input.aborted.Load() {
				t.Fatal("failed probe input was not aborted before Dial returned")
			}
			registry.mu.Lock()
			defer registry.mu.Unlock()
			if len(registry.cameras) != 0 || len(camera.profiles) != 0 || camera.refs != 0 ||
				camera.mainSessions != 0 || camera.otherSessions != 0 {
				t.Fatalf("setup retained camera/session: %+v", camera)
			}
			key := ProfileKey{Stream: baichuan.StreamMain}
			if users := camera.epochs[key].aac.users; users != 0 {
				t.Fatalf("setup retained %d AAC epoch users", users)
			}
		})
	}
}

func TestRegistryOptionalTalkFailureKeepsMedia(t *testing.T) {
	unsupported := &baichuan.UnsupportedTalkError{Reason: "sentinel-camera-xml-private"}
	for _, cause := range []error{context.DeadlineExceeded, &baichuan.StatusError{Command: 10, Code: 500},
		errors.New("sentinel-user sentinel-pass sentinel-camera-xml-private"),
		baichuan.ErrTalkFormatUnavailable, baichuan.ErrNoSpeaker, unsupported} {
		t.Run(errorClass(cause), func(t *testing.T) {
			input := newFakeProfileInput()
			input.talkErr = cause
			registry := testRegistry(func(context.Context, *Camera, source) (profileInput, error) { return input, nil })
			var logs bytes.Buffer
			registry.log = zerolog.New(&logs)
			url := "reolink://sentinel-user:sentinel-pass@camera/main?audio=0"
			if cause == baichuan.ErrTalkFormatUnavailable || cause == baichuan.ErrNoSpeaker || cause == unsupported {
				url += "&options=talkrate:8000"
			}
			producer := dialTestProducer(t, registry, url)
			t.Cleanup(func() { _ = producer.Stop() })
			if producer.talk != nil || len(producer.Medias) != 1 || input.talks.Load() != 1 || input.closed.Load() {
				t.Fatal("optional talk failure changed media ownership or advertised talk")
			}
			text := logs.String()
			rateWarning := strings.Contains(text, `"requested_rate_hz":8000`) &&
				strings.Contains(text, `"reason":"requested talk format unavailable"`)
			if cause == baichuan.ErrTalkFormatUnavailable && (input.probeRate.Load() != 8000 || !rateWarning) {
				t.Fatalf("missing requested rate or warning: rate=%d, log=%s", input.probeRate.Load(), text)
			}
			if cause != baichuan.ErrTalkFormatUnavailable && strings.Contains(text, `"requested_rate_hz"`) {
				t.Fatalf("unexpected request rate warning: %s", text)
			}
			if cause == baichuan.ErrNoSpeaker && !strings.Contains(text, `"reason":"device reports no speaker"`) {
				t.Fatalf("missing speaker diagnosis: %s", text)
			}
			for _, secret := range []string{"sentinel-user", "sentinel-pass", "sentinel-camera-xml-private", "reolink://"} {
				if strings.Contains(text, secret) {
					t.Fatalf("probe warning exposed %s", secret)
				}
			}
			for _, field := range []string{`"level":"warn"`, `"camera":"camera:9000"`, `"channel":0`,
				`"profile":"` + string(baichuan.StreamMain) + `"`, `"generation":1`, `"error_class":"` + errorClass(cause) + `"`} {
				if !strings.Contains(text, field) {
					t.Fatalf("missing warning field %s: %s", field, text)
				}
			}
			if strings.Count(text, `"level":"warn"`) != 1 {
				t.Fatalf("expected one warning: %s", text)
			}
			packets := make(chan *rtp.Packet, 2)
			sender := core.NewSender(producer.video.Media, producer.video.Codec)
			sender.Handler = func(packet *rtp.Packet) { packets <- packet }
			sender.HandleRTP(producer.video)
			defer sender.Close()
			startTestProducer(producer)
			timestamp := recvRTP(t, packets, "replayed video").Timestamp
			input.queuePackets(testH264PFrame(1_050_000))
			if recvRTP(t, packets, "live video").Timestamp == timestamp {
				t.Fatal("media did not advance after replay")
			}
		})
	}
}

func TestRegistryRejectsSpeakerlessTalkOnlyAtRequestedRate(t *testing.T) {
	input := newFakeProfileInput()
	input.talkErr = baichuan.ErrNoSpeaker
	registry := testRegistry(func(context.Context, *Camera, source) (profileInput, error) { return input, nil })
	producer, err := registry.Dial("reolink://admin:secret@camera/main?video=0&audio=0&options=talkrate:8000")
	if producer != nil || !errors.Is(err, baichuan.ErrNoSpeaker) || !input.closed.Load() {
		t.Fatalf("speakerless talk-only dial returned producer=%t, error=%v, closed=%t", producer != nil, err, input.closed.Load())
	}
}

type observedDoneContext struct {
	context.Context
	requested chan struct{}
	resume    chan struct{}
	once      sync.Once
}

func (c *observedDoneContext) Done() <-chan struct{} {
	c.once.Do(func() {
		close(c.requested)
		if c.resume != nil {
			<-c.resume
		}
	})
	return c.Context.Done()
}

type shutdownInput struct {
	*fakeProfileInput
	abortErr error
}

func (i *shutdownInput) Close() error {
	<-i.done
	return i.abortErr
}

func (i *shutdownInput) Abort() error {
	_ = i.fakeProfileInput.Abort()
	return i.abortErr
}

func TestProducerStopAbortsAndCachesError(t *testing.T) {
	abortErr := errors.New("transport close failed")
	input := &shutdownInput{fakeProfileInput: newFakeProfileInput(), abortErr: abortErr}
	registry := testRegistry(func(context.Context, *Camera, source) (profileInput, error) { return input, nil })
	var logs bytes.Buffer
	registry.log = zerolog.New(&logs).Level(zerolog.WarnLevel)
	producer := dialTestProducer(t, registry, "reolink://test:test@camera/main?backchannel=0")
	// Hold the first talk lock until the owned transport is aborted.
	producer.talkMu.Lock()
	go func() {
		<-input.done
		producer.talkMu.Unlock()
	}()
	results := make(chan error, 4)
	for range cap(results) {
		go func() { results <- producer.Stop() }()
	}
	var first error
	for range cap(results) {
		select {
		case err := <-results:
			if !errors.Is(err, context.DeadlineExceeded) || !errors.Is(err, abortErr) {
				t.Fatalf("missing shutdown error: %v", err)
			}
			if first == nil {
				first = err
			} else if err != first {
				t.Fatal("concurrent Stop returned a different cached error")
			}
		case <-time.After(5 * time.Second):
			t.Fatal("Stop did not abort the owned input before waiting for talk locks")
		}
	}
	if producer.Stop() != first {
		t.Fatal("repeated Stop returned a different cached error")
	}
	text := logs.String()
	if strings.Count(text, `"message":"reolink shutdown grace expired"`) != 1 ||
		!strings.Contains(text, `"level":"warn"`) || !strings.Contains(text, `"error_class":"timeout"`) ||
		!strings.Contains(text, `"camera":"camera:9000"`) || !strings.Contains(text, `"channel":0`) ||
		!strings.Contains(text, `"profile":"mainStream"`) || strings.Contains(text, "reolink://") {
		t.Fatalf("unexpected shutdown warning: %s", text)
	}
	registry.mu.Lock()
	defer registry.mu.Unlock()
	if len(registry.cameras) != 0 {
		t.Fatal("Stop retained its camera session")
	}
}
