package baichuan

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

func TestClientTalk(t *testing.T) {
	cam := newTestCamera(t, "admin", "password", nil)
	client := cam.client

	cameraErr := cam.serve(t, true, func(state cipherState) error {
		return serveTalk(cam.peer, cam.cfg, state)
	})

	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	preview, err := client.StartPreview(ctx, 2, StreamMain)
	requireNoError(t, err)
	var unsupported *UnsupportedTalkError
	if _, err = client.ProbeTalkAtRate(ctx, 2, 48000); !errors.As(err, &unsupported) || !errors.Is(err, ErrTalkFormatUnavailable) {
		t.Fatalf("unavailable talk rate returned %v", err)
	}
	if talk, err := client.StartTalkAtRate(ctx, 2, 48000); talk != nil || !errors.As(err, &unsupported) {
		t.Fatalf("unavailable talk rate returned talk present=%t and error %v", talk != nil, err)
	}
	for _, test := range []struct{ request, want uint32 }{{8000, 8000}, {0, 16000}} {
		probed, err := client.ProbeTalkAtRate(ctx, 2, test.request)
		requireNoError(t, err)
		talk, err := client.StartTalkAtRate(ctx, 2, test.request)
		requireNoError(t, err)
		packet, err := preview.Read(ctx)
		if err != nil || packet.Kind != MediaInfo {
			t.Fatalf("unexpected info packet: %+v, %v", packet, err)
		}
		format := talk.Format()
		if format != probed || format.SampleRate != test.want || format.SamplePrecision != 16 || format.SamplesPerBlock != 1016 {
			t.Fatalf("unexpected format: probed=%+v started=%+v", probed, format)
		}
		encoder := ADPCMEncoder{}
		block, err := encoder.EncodeBlock(make([]int16, format.SamplesPerBlock))
		requireNoError(t, err)
		requireNoError(t, talk.WriteBlock(ctx, block))
		requireNoError(t, talk.Close(ctx))
		if err = talk.Close(ctx); err != nil {
			t.Fatalf("second close: %v", err)
		}
	}
	requireNoError(t, preview.Close())
	requireNoError(t, <-cameraErr)
}

func TestProbeTalkAtRateUsesExplicitSpeakerCapability(t *testing.T) {
	for _, test := range []struct {
		name, support string
		want          error
	}{
		{"speakerless", `<channelNum>1</channelNum><audioTalk>0</audioTalk>`, ErrNoSpeaker},
		{"multi-channel", `<channelNum>8</channelNum><audioTalk>0</audioTalk>`, nil},
	} {
		t.Run(test.name, func(t *testing.T) {
			cam := newTestCamera(t, "admin", "password", nil)
			cameraErr := cam.serve(t, true, func(state cipherState) error {
				ability := `<body><TalkAbility><duplexList><duplex>fullDuplex</duplex></duplexList>` +
					`<audioStreamModeList><audioStreamMode>speaker</audioStreamMode></audioStreamModeList>` +
					`<audioConfigList><audioConfig><audioType>adpcm</audioType><sampleRate>8000</sampleRate>` +
					`<samplePrecision>16</samplePrecision><lengthPerEncoder>1016</lengthPerEncoder></audioConfig></audioConfigList>` +
					`</TalkAbility></body>`
				for _, reply := range []struct {
					command uint32
					body    string
				}{
					{commandTalkAbility, ability},
					{commandSupport, `<body><Support>` + test.support + `</Support></body>`},
				} {
					request, err := readTestMessage(cam.peer, cam.cfg.Limits, state, false)
					if err != nil {
						return err
					}
					if request.header.Command != reply.command || request.header.Channel != 0 {
						return fmt.Errorf("unexpected request: %+v", request.header)
					}
					if err := writeTestReply(cam.peer, request.header, 200, nil, []byte(reply.body), state, false); err != nil {
						return err
					}
				}
				return nil
			})
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()
			format, err := cam.client.ProbeTalkAtRate(ctx, 0, 8000)
			requireNoError(t, <-cameraErr)
			if !errors.Is(err, test.want) || err == nil && format.SampleRate != 8000 {
				t.Fatalf("ProbeTalkAtRate returned %+v, %v; want error %v", format, err, test.want)
			}
		})
	}
}

func TestReportsNoSpeaker(t *testing.T) {
	for _, test := range []struct {
		body string
		want bool
	}{
		{`<channelNum>1</channelNum><audioTalk> 0 </audioTalk>`, true},
		{`<channelNum>1</channelNum><audioTalk>1</audioTalk>`, false},
		{`<channelNum>1</channelNum><audioTalk/>`, false},
		{`<channelNum>1</channelNum><item><audioTalk>0</audioTalk></item>`, false},
		{`<channelNum>8</channelNum><audioTalk>0</audioTalk>`, false},
		{`<audioTalk>0</audioTalk>`, false},
	} {
		body := []byte(`<body><Support>` + test.body + `</Support></body>`)
		if got := reportsNoSpeaker(body); got != test.want {
			t.Errorf("reportsNoSpeaker(%s) = %t, want %t", test.body, got, test.want)
		}
	}
}

func TestSpeakerQueryCanTimeOut(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		cam := newTestCamera(t, "admin", "password", nil)
		result := make(chan bool, 1)
		go func() { result <- cam.client.noSpeaker(context.Background()) }()
		// Backpressure before the request is written must not spend the reply budget.
		time.Sleep(300 * time.Millisecond)
		request, err := readFrame(cam.peer, cam.cfg.Limits)
		requireNoError(t, err)
		if request.header.Command != commandSupport {
			t.Fatalf("expected Support query, got %d", request.header.Command)
		}
		start := time.Now()
		if <-result || cam.client.ctx.Err() != nil {
			t.Fatal("an unanswered Support query hid talkback or closed the client")
		}
		if elapsed := time.Since(start); elapsed != 250*time.Millisecond {
			t.Fatalf("optional reply waited %v", elapsed)
		}
	})
}

func TestCanceledTalkConfigReleasesSpeaker(t *testing.T) {
	for _, test := range []struct {
		name   string
		status uint16
		stop   bool
	}{
		{name: "late acceptance", status: 200, stop: true},
		{name: "missing reply", stop: true},
		{name: "late refusal", status: 409},
	} {
		t.Run(test.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				cam := newTestCamera(t, "admin", "password", func(cfg *Config) { cfg.Limits.MaxPending = 1 })
				requireNoError(t, cam.peer.SetDeadline(time.Now().Add(3*time.Second)))
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				done := make(chan error, 1)
				go func() {
					if err := cam.client.startTalk(ctx, talkConfig{Channel: 2}); !errors.Is(err, context.Canceled) {
						t.Errorf("start returned %v, want cancellation", err)
					}
					if cam.client.ctx.Err() != nil {
						t.Error("canceling talk setup closed the client")
					}
					done <- cam.client.Close()
				}()
				read := func(command uint32) header {
					packet, err := readFrame(cam.peer, cam.cfg.Limits)
					requireNoError(t, err)
					if h := packet.header; h.Command != command || h.Channel != 2 || h.Stream != 0 {
						t.Fatalf("want channel 2 command %d, got %+v", command, h)
					}
					return packet.header
				}
				reply := func(h header, status uint16) {
					requireNoError(t, writeTestReply(cam.peer, h, status, nil, nil, cipherState{}, false))
				}
				start := read(commandTalkConfig)
				cancel()
				if test.status != 0 {
					synctest.Wait() // Let the client enter its canceled-reply wait.
					reply(start, test.status)
				}
				if test.stop {
					reply(read(commandStopTalk), 200)
				}
				packet, err := readFrame(cam.peer, cam.cfg.Limits)
				if !errors.Is(err, io.EOF) {
					t.Fatalf("unexpected command %d after cleanup: %v", packet.header.Command, err)
				}
				requireNoError(t, <-done)
			})
		})
	}
}

func TestTalkWriteFailureEndsSharedPreview(t *testing.T) {
	cfg, err := NewConfig("camera.local", "admin", "password").normalized()
	requireNoError(t, err)
	client := newClient(context.Background(), cfg, &failingTransport{closed: make(chan struct{})})
	defer client.Close()
	preview := &Preview{client: client, done: make(chan struct{}), messages: make(chan message)}
	requireNoError(t, client.addPreview(preview))
	format := TalkFormat{SampleRate: 16000, SamplePrecision: 16, SamplesPerBlock: 4}
	talk := &Talk{client: client, format: format, closeDone: make(chan struct{})}
	encoder := ADPCMEncoder{}
	block, err := encoder.EncodeBlock(make([]int16, format.SamplesPerBlock))
	requireNoError(t, err)
	if err = talk.WriteBlock(context.Background(), block); !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatalf("unexpected talk transport error: %v", err)
	}
	select {
	case <-client.Done():
	default:
		t.Fatal("talk transport failure left shared client active")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if _, err = preview.Read(ctx); !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatalf("shared preview lost transport error: %v", err)
	}
	requireNoError(t, client.Close())
	requireNoError(t, talk.Close(ctx))
}

func serveTalk(conn net.Conn, cfg Config, aes cipherState) error {
	preview, err := readTestMessage(conn, cfg.Limits, aes, false)
	if err != nil {
		return err
	}
	if preview.header.Command != commandPreview || preview.header.Channel != 2 || preview.header.Stream != 0 {
		return fmt.Errorf("invalid preview request: %+v", preview.header)
	}
	if err = writeTestReply(conn, preview.header, 200, nil, nil, aes, false); err != nil {
		return err
	}
	for _, rate := range []int{0, 0, 0, 8000, 0, 16000} {
		ability, err := readTestMessage(conn, cfg.Limits, aes, false)
		if err != nil {
			return err
		}
		if ability.header.Command != commandTalkAbility || ability.header.Channel != 2 || ability.header.Stream != 0 ||
			!strings.Contains(string(ability.extension), "<channelId>2</channelId>") {
			return fmt.Errorf("invalid talk ability request: %+v %s", ability.header, ability.extension)
		}
		body := []byte(`<body><TalkAbility version="1.1"><duplexList><duplex>fullDuplex</duplex></duplexList><audioStreamModeList><audioStreamMode>speaker</audioStreamMode></audioStreamModeList>` +
			`<audioConfigList><audioConfig><audioType>adpcm</audioType><sampleRate>8000</sampleRate><samplePrecision>16</samplePrecision><lengthPerEncoder>1016</lengthPerEncoder><soundTrack>mono</soundTrack></audioConfig></audioConfigList>` +
			`<audioConfigList><audioConfig><audioType>adpcm</audioType><sampleRate>16000</sampleRate><samplePrecision>16</samplePrecision><lengthPerEncoder>1016</lengthPerEncoder><soundTrack>mono</soundTrack></audioConfig></audioConfigList></TalkAbility></body>`)
		if err = writeTestReply(conn, ability.header, 200, nil, body, aes, false); err != nil {
			return err
		}
		if rate == 0 {
			continue
		}

		config, err := readTestMessage(conn, cfg.Limits, aes, false)
		if err != nil {
			return err
		}
		if config.header.Command != commandTalkConfig || config.header.Channel != 2 || config.header.Stream != 0 ||
			!strings.Contains(string(config.payload), "<TalkConfig") ||
			!strings.Contains(string(config.payload), fmt.Sprintf("<sampleRate>%d</sampleRate>", rate)) ||
			!strings.Contains(string(config.payload), "<lengthPerEncoder>1016</lengthPerEncoder>") {
			return fmt.Errorf("invalid talk config: %+v %s", config.header, config.payload)
		}
		if err = writeTestReply(conn, preview.header, 200, []byte("<body><binaryData>1</binaryData></body>"), infoFixture(), aes, true); err != nil {
			return err
		}
		if err = writeTestReply(conn, config.header, 200, nil, nil, aes, false); err != nil {
			return err
		}

		data, err := readTestMessage(conn, cfg.Limits, aes, true)
		if err != nil {
			return err
		}
		if data.header.Command != commandTalkData || len(data.payload) != 528 ||
			binary.LittleEndian.Uint32(data.payload) != mediaADPCM ||
			binary.LittleEndian.Uint16(data.payload[4:6]) != 516 {
			return fmt.Errorf("invalid talk data: %+v payload=%d", data.header, len(data.payload))
		}

		stop, err := readTestMessage(conn, cfg.Limits, aes, false)
		if err != nil {
			return err
		}
		if stop.header.Command != commandStopTalk || stop.header.Channel != 2 || stop.header.Stream != 0 {
			return fmt.Errorf("invalid stop talk: %+v", stop.header)
		}
		if err = writeTestReply(conn, stop.header, 200, nil, nil, aes, false); err != nil {
			return err
		}
	}
	stopPreview, err := readTestMessage(conn, cfg.Limits, aes, false)
	if err != nil {
		return err
	}
	if stopPreview.header.Command != commandStopPreview || stopPreview.header.Channel != 2 ||
		stopPreview.header.Stream != 0 {
		return fmt.Errorf("invalid stop preview: %+v", stopPreview.header)
	}
	return writeTestReply(conn, stopPreview.header, 200, nil, nil, aes, false)
}

func TestSelectTalkConfigSkipsInvalidADPCMProfile(t *testing.T) {
	ability := &talkAbility{
		Duplexes: []talkDuplex{{Value: "fullDuplex"}},
		Modes:    []talkMode{{Value: "speaker"}},
	}
	for _, option := range []struct {
		samples uint32
		track   string
	}{{1016, "stereo"}, {1015, "mono"}, {1016, "mono"}} {
		ability.Configs = append(ability.Configs, struct {
			Value talkAudioConfig `xml:"audioConfig"`
		}{Value: talkAudioConfig{
			AudioType: "adpcm", SampleRate: 16000, SamplePrecision: 16,
			SamplesPerBlock: option.samples, SoundTrack: option.track,
		}})
	}
	for _, sampleRate := range []uint32{0, 16000} {
		config, err := selectTalkConfig(0, ability, sampleRate)
		requireNoError(t, err)
		if config.Audio.SamplesPerBlock != 1016 || config.Audio.SoundTrack != "mono" {
			t.Fatalf("selected unsafe profile: %+v", config.Audio)
		}
	}
}

func TestDecodeTalkAbilityLimits(t *testing.T) {
	for _, body := range [][]byte{
		[]byte(strings.Repeat(" ", maxTalkAbilityBody+1)),
		[]byte(`<body><TalkAbility>` + strings.Repeat(`<duplexList><duplex>fullDuplex</duplex></duplexList>`,
			maxTalkAbilityOptions+1) + `</TalkAbility></body>`),
		[]byte(`<body><TalkAbility version="` + strings.Repeat("v", maxTalkAbilityText+1) +
			`"></TalkAbility></body>`),
	} {
		if _, err := decodeTalkAbility(body); err == nil {
			t.Fatal("accepted oversized talk ability")
		}
	}
}

func TestSelectTalkConfigRejectsIncompleteAbility(t *testing.T) {
	valid := talkAudioConfig{
		AudioType: "adpcm", SampleRate: 16000, SamplePrecision: 16,
		SamplesPerBlock: 1016, SoundTrack: "mono",
	}
	for _, test := range []struct {
		name    string
		ability talkAbility
	}{
		{name: "duplex", ability: talkAbility{Modes: []talkMode{{Value: "speaker"}}}},
		{name: "mode", ability: talkAbility{Duplexes: []talkDuplex{{Value: "fullDuplex"}}}},
		{name: "ADPCM", ability: talkAbility{
			Duplexes: []talkDuplex{{Value: "fullDuplex"}}, Modes: []talkMode{{Value: "speaker"}},
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			if test.name != "ADPCM" {
				test.ability.Configs = append(test.ability.Configs, struct {
					Value talkAudioConfig `xml:"audioConfig"`
				}{Value: valid})
			}
			if _, err := selectTalkConfig(0, &test.ability, 0); err == nil {
				t.Fatal("accepted incomplete talk ability")
			}
		})
	}
}

func TestADPCMEncoder(t *testing.T) {
	encoder := ADPCMEncoder{}
	block, err := encoder.EncodeBlock([]int16{0, 0})
	requireNoError(t, err)
	if len(block) != 5 || string(block) != "\x00\x00\x00\x00\x00" {
		t.Fatalf("unexpected silence block: %x", block)
	}
	for _, samples := range [][]int16{nil, {1}, {1, 2, 3}} {
		if _, err = encoder.EncodeBlock(samples); err == nil {
			t.Fatalf("accepted %d samples", len(samples))
		}
	}
}

func TestTalkWriteBlock(t *testing.T) {
	cfg, err := NewConfig("camera.local", "admin", "password").normalized()
	requireNoError(t, err)
	for _, test := range []struct {
		samples      int
		encodedBytes int
	}{{4, 2}, {512, 256}, {1016, 508}, {1024, 512}} {
		t.Run(fmt.Sprint(test.samples), func(t *testing.T) {
			block, err := (&ADPCMEncoder{}).EncodeBlock(make([]int16, test.samples))
			requireNoError(t, err)
			capture := &talkCapture{}
			client := &Client{cfg: cfg, conn: capture, reqs: make(map[pendingKey]pendingRequest)}
			talk := &Talk{client: client, format: TalkFormat{SamplesPerBlock: uint32(test.samples)}}
			for range 2 {
				requireNoError(t, talk.WriteBlock(context.Background(), block))
			}
			packet := capture.Bytes()
			if len(packet) < 24 {
				t.Fatalf("missing talk frame header: %d bytes", len(packet))
			}
			payloadSize := binary.LittleEndian.Uint32(packet[8:12])
			if payloadSize < uint32(12+len(block)) || 2*(24+uint64(payloadSize)) != uint64(len(packet)) {
				t.Fatalf("invalid talk frame size: payload=%d capture=%d", payloadSize, len(packet))
			}
			frameSize := 24 + int(payloadSize)
			first, second := packet[:frameSize], packet[frameSize:]
			firstSequence := binary.LittleEndian.Uint16(first[14:16])
			secondSequence := binary.LittleEndian.Uint16(second[14:16])
			if firstSequence+1 != secondSequence {
				t.Fatalf("outer request sequence did not advance: %d then %d", firstSequence, secondSequence)
			}
			if !bytes.Equal(first[:14], second[:14]) || !bytes.Equal(first[16:], second[16:]) {
				t.Fatal("repeated writes changed data or request header beyond the outer sequence")
			}
			payload := first[24:]
			if got, want := binary.LittleEndian.Uint16(payload[10:12]), uint16(test.encodedBytes); got != want {
				t.Fatalf("talk size field = %d, want encoded bytes minus ADPCM state %d", got, want)
			}
			want := make([]byte, len(payload))
			binary.LittleEndian.PutUint32(want, mediaADPCM)
			binary.LittleEndian.PutUint16(want[4:6], uint16(len(block)+4))
			binary.LittleEndian.PutUint16(want[6:8], uint16(len(block)+4))
			binary.LittleEndian.PutUint16(want[8:10], 0x0100)
			binary.LittleEndian.PutUint16(want[10:12], uint16(test.encodedBytes))
			copy(want[12:], block)
			if !bytes.Equal(payload, want) {
				t.Fatal("talk payload differs outside its size-derived inner field")
			}
		})
	}
}

type talkCapture struct{ bytes.Buffer }

func (*talkCapture) SetWriteDeadline(time.Time) error { return nil }
func (*talkCapture) Close() error                     { return nil }

func TestDecodeADPCMBlock(t *testing.T) {
	samples, err := DecodeADPCMBlock([]byte{0, 0, 0, 0, 0x10})
	requireNoError(t, err)
	if len(samples) != 2 || samples[0] != 1 || samples[1] != 1 {
		t.Fatalf("unexpected samples: %v", samples)
	}
	for _, block := range [][]byte{nil, {0, 0, 0, 0}, {0, 0, 89, 0, 0}} {
		if _, err = DecodeADPCMBlock(block); err == nil {
			t.Fatalf("accepted invalid block: %x", block)
		}
	}
}

func FuzzDecodeADPCMBlock(f *testing.F) {
	f.Add([]byte{0, 0, 0, 0, 0x10})
	f.Add([]byte{0, 0, 89, 0, 0})
	f.Fuzz(func(t *testing.T, block []byte) {
		_, _ = DecodeADPCMBlock(block)
	})
}
