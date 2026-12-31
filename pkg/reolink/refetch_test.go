package reolink

import (
	"bytes"
	"context"
	"errors"
	"io"
	"testing"
	"time"

	"github.com/AlexxIT/go2rtc/pkg/baichuan"
	"github.com/pion/rtp"
)

func TestRefetchOverlapIgnoresNonpictures(t *testing.T) {
	for _, invalid := range []bool{false, true} {
		p := Producer{source: &source{}, pipeline: *configuredPipeline(t, testVideoKeyframe("H265", 0)), history: &refetchHistory{}}
		input := newScriptedProfileInput(64)
		_, err := p.pipeline.frame(testVideoKeyframe("H265", 1_000_000))
		requireNoError(t, err)
		for n := range refetchTail {
			packet := testVideoPFrame("H265", 1_050_000+uint32(n)*50_000)
			packet.Data = annexB([]byte{0x44, 1, 0x80}, []byte{2, 1, 0x80, byte(n + 1)})
			input.queuePackets(packet)
			owned := packet
			owned.Data = bytes.Clone(packet.Data)
			frame, err := p.pipeline.frame(owned)
			requireNoError(t, err)
			p.history.record(frame, packet.Timestamp, packet.Kind)
			if n == refetchTail/2 {
				data := annexB([]byte{0x44, 1, 0x80})
				if invalid {
					data = annexB([]byte{0x44, 1, 0x81})
				}
				input.queuePackets(baichuan.MediaPacket{Kind: baichuan.MediaVideoP, Codec: "H265", Data: data})
			}
		}
		input.queuePackets(baichuan.MediaPacket{Kind: baichuan.MediaVideoP, Codec: "H265", Data: annexB([]byte{0x4e, 1, 0x80})},
			testVideoPFrame("H265", p.history.raw+50_000))
		input.results <- inputResult{err: io.EOF}
		replay, err := p.readHistory(t.Context(), input, p.history.cadence())
		if invalid {
			if !errors.Is(err, errReadBeforeOverlap) {
				t.Fatalf("invalid parameters preserved overlap: %v", err)
			}
		} else if err != nil || len(replay.packets) != 1 {
			t.Fatalf("ignored nonpicture broke overlap or alignment: packets=%d err=%v", len(replay.packets), err)
		}
	}
}

func TestProducerRefetch(t *testing.T) {
	for _, scenario := range []string{
		"resume", "different audio", "video skip", "stop during history read",
	} {
		t.Run(scenario, func(t *testing.T) {
			resumes := scenario == "resume"
			live := newFakeProfileInput()
			live.discovery.device.Model = "E340"
			history := newScriptedProfileInput(32)
			request := make(chan source, 1)
			reading := make(chan struct{})
			registry := testRegistry(func(_ context.Context, _ *Camera, s source) (profileInput, error) {
				if s.preRecord == 0 {
					return live, nil
				}
				if !live.aborted.Load() {
					return nil, errors.New("history overlapped original connection")
				}
				request <- s
				if scenario == "stop during history read" {
					return &blockedHistoryInput{history, reading}, nil
				}
				return history, nil
			})
			producer := dialTestProducer(t, registry, "reolink://admin:secret@camera/main?backchannel=0&options=refetch")
			defer producer.Stop()
			video := make(chan *rtp.Packet, 32)
			audio := make(chan *rtp.Packet, 32)
			tapReceiver(producer.video, video)
			tapReceiver(producer.audio, audio)
			done := startTestProducer(producer)
			lastVideo, lastAudio := recvRTP(t, video, "video receiver"), recvRTP(t, audio, "audio receiver")
			raw := uint32(1_000_000)
			for i := range 8 {
				raw += 64_000
				aac := testAAC(0)
				aac.Data[len(aac.Data)-1] = byte(i + 1)
				live.queuePackets(testH264PFrame(raw), aac)
				lastVideo, lastAudio = recvRTP(t, video, "video receiver"), recvRTP(t, audio, "audio receiver")
				aac = testAAC(0)
				aac.Data[len(aac.Data)-1] = byte(i + 1)
				if scenario == "different audio" && i == 7 {
					aac.Data[len(aac.Data)-1]++
				}
				history.queuePackets(testH264PFrame(raw), aac)
			}
			next := raw + 64_000
			if scenario == "video skip" {
				next += 1_000_000
			}
			history.queuePackets(testH264PFrame(next), testAAC(0))
			if !resumes {
				history.results <- inputResult{err: io.EOF}
			}
			live.results <- inputResult{err: io.ErrUnexpectedEOF}
			select {
			case s := <-request:
				if s.preRecord != 25 {
					t.Fatalf("history length: %d", s.preRecord)
				}
			case <-time.After(time.Second):
				t.Fatal("no refetch request")
			}
			if !resumes {
				switch scenario {
				case "stop during history read":
					select {
					case <-reading:
					case <-time.After(time.Second):
						t.Fatal("history read did not start")
					}
					if input, err := producer.activeTalkInput(); err == nil || input != nil {
						t.Fatal("unverified history exposed to talk")
					}
					if err := producer.Stop(); !errors.Is(err, context.DeadlineExceeded) || !history.aborted.Load() {
						t.Fatalf("shutdown did not abort blocked history: %v", err)
					}
				default:
					if err := <-done; !errors.Is(err, io.ErrUnexpectedEOF) || !history.aborted.Load() {
						t.Fatalf("fallback did not preserve failure and close history: %v", err)
					}
				}
				if len(video)+len(audio) != 0 {
					t.Fatal("unverified history reached a receiver")
				}
				return
			}
			if v := recvRTP(t, video, "video receiver"); v.Timestamp-lastVideo.Timestamp != 5760 {
				t.Fatal("handoff repeated overlap or changed the original video clock")
			}
			a := recvRTP(t, audio, "audio receiver")
			if input, err := producer.activeTalkInput(); err != nil || input == live {
				t.Fatal("verified history input unavailable for talk")
			}
			if producer.diagnostics().CameraModel != "E340" {
				t.Fatal("refetch lost the live camera metadata")
			}
			if a.Timestamp-lastAudio.Timestamp != 1024 ||
				a.SequenceNumber != lastAudio.SequenceNumber+1 || a.SSRC != lastAudio.SSRC ||
				len(video)+len(audio) != 0 {
				t.Fatal("handoff repeated overlap or changed the original audio clock")
			}
			history.results <- inputResult{err: io.EOF}
			if err := <-done; !errors.Is(err, io.EOF) || !history.aborted.Load() || len(request) != 0 {
				t.Fatalf("second failure did not use ordinary reconnect: %v", err)
			}
		})
	}
}

type blockedHistoryInput struct {
	*fakeProfileInput
	reading chan struct{}
}

func (i *blockedHistoryInput) Read(context.Context) (baichuan.MediaPacket, error) {
	close(i.reading)
	select {
	case <-i.done:
	case <-time.After(5 * time.Second):
	}
	return baichuan.MediaPacket{}, io.EOF
}
