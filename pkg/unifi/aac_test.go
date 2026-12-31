package unifi

import (
	"encoding/binary"
	"math"
	"testing"
	"time"

	"github.com/AlexxIT/go2rtc/pkg/aac"
	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/g722"
	"github.com/AlexxIT/go2rtc/pkg/transcode"
	"github.com/pion/rtp"
)

func g722SinePackets(freq float64, count int) [][]byte {
	var enc g722.Encoder
	const samplesPerPkt = 320 // 20 ms at 16 kHz
	pkts := make([][]byte, count)
	pcm := make([]int16, samplesPerPkt)
	sample := 0
	for i := range count {
		for j := range samplesPerPkt {
			pcm[j] = int16(12000 * math.Sin(2*math.Pi*freq*float64(sample)/16000))
			sample++
		}
		out := make([]byte, samplesPerPkt/2)
		enc.Encode(out, pcm)
		pkts[i] = out
	}
	return pkts
}

func startClient(t *testing.T, c *Client) {
	t.Helper()
	done := make(chan error, 1)
	go func() { done <- c.Start() }()
	t.Cleanup(func() {
		_ = c.Stop()
		if err := <-done; err != nil {
			t.Errorf("Start() = %v", err)
		}
	})
}

func TestAudioParamNegotiation(t *testing.T) {
	p := newProtect(t)

	// Invalid audio params rejected
	for _, bad := range []string{"&audio=mp3", "&audio=g722", "&audio=aac/12345"} {
		if _, err := Dial(p.source() + bad); err == nil {
			t.Fatalf("expected error for %q", bad)
		}
	}

	webrtcMic := &core.Media{
		Kind:      core.KindAudio,
		Direction: core.DirectionRecvonly,
		Codecs: []*core.Codec{
			{Name: core.CodecOpus, ClockRate: 48000, Channels: 2},
			{Name: core.CodecG722, ClockRate: 8000},
			{Name: core.CodecPCMU, ClockRate: 8000},
			{Name: core.CodecPCMA, ClockRate: 8000},
		},
	}

	// Default: WebRTC picks Opus passthrough; non-Opus client picks G.722 -> AAC
	cDef, err := Dial(p.source())
	noErr(t, err)
	defer cDef.Stop()
	_, got := transcode.MatchMedia(cDef.Medias[0], webrtcMic)
	eq(t, core.CodecOpus, got.Name)

	nonOpusMic := &core.Media{
		Kind:      core.KindAudio,
		Direction: core.DirectionRecvonly,
		Codecs:    webrtcMic.Codecs[1:],
	}
	_, got = transcode.MatchMedia(cDef.Medias[0], nonOpusMic)
	eq(t, core.CodecG722, got.Name)

	// &audio=aac and &audio=aac/22050: WebRTC picks G.722 (16 kHz) -> AAC
	for _, param := range []string{"&audio=aac", "&audio=aac/22050"} {
		cAAC, err := Dial(p.source() + param)
		noErr(t, err)
		_, got := transcode.MatchMedia(cAAC.Medias[0], webrtcMic)
		eq(t, core.CodecG722, got.Name)
		noErr(t, cAAC.Stop())
	}
}

func TestAACTalkbackFromG722(t *testing.T) {
	p := newProtect(t)
	p.setSession(Session{
		URL:          "udp://" + p.udp.LocalAddr().String(),
		Codec:        "aac",
		SamplingRate: 22050,
	})

	c, err := Dial(p.source() + "&audio=aac")
	noErr(t, err)
	startClient(t, c)

	g722Codec := &core.Codec{Name: core.CodecG722, ClockRate: 8000}
	tr := core.NewReceiver(c.Medias[0], g722Codec)
	noErr(t, c.AddTrack(c.Medias[0], c.Medias[0].Codecs[0], tr))

	// Stream 20 x 20 ms G.722 frames so the session opens and the AAC encoder
	// produces multiple 1024-sample ADTS frames at 22.05 kHz.
	go func() {
		for i, pl := range g722SinePackets(660, 20) {
			tr.WriteRTP(&rtp.Packet{
				Header:  rtp.Header{Version: 2, PayloadType: 9, Timestamp: uint32(i) * 160, SSRC: 1},
				Payload: pl,
			})
			time.Sleep(5 * time.Millisecond)
		}
	}()

	var dec *aac.Decoder
	var nonZero int
	for range 3 {
		raw := p.readRaw(t)
		if !aac.IsADTS(raw) {
			t.Fatalf("expected ADTS frame, got %x", raw[:min(len(raw), 16)])
		}
		eq(t, len(raw), int(aac.ReadADTSSize(raw)))
		gotCodec := aac.ADTSToCodec(raw)
		eq(t, uint32(22050), gotCodec.ClockRate)
		eq(t, uint8(1), gotCodec.Channels)

		if dec == nil {
			dec, err = aac.NewDecoder(aac.LCConfig(gotCodec))
			noErr(t, err)
		}
		pcm, err := dec.Decode(nil, raw[aac.ADTSHeaderLen(raw):])
		noErr(t, err)
		for _, s := range pcm {
			if s != 0 {
				nonZero++
			}
		}
	}
	if nonZero == 0 {
		t.Fatal("decoded AAC audio was completely silent")
	}
}

func TestAACOverrideAndMultiClientSwitch(t *testing.T) {
	prev := switchTimeout
	t.Cleanup(func() { switchTimeout = prev })
	switchTimeout = 80 * time.Millisecond

	// Simulate AI Turret: Protect advertises opus/24000 on rtp://, user forces &audio=aac/22050
	p := newProtect(t)
	p.setSession(Session{
		URL:          "rtp://" + p.udp.LocalAddr().String(),
		Codec:        "opus",
		SamplingRate: 24000,
	})

	c, err := Dial(p.source() + "&audio=aac/22050")
	noErr(t, err)
	startClient(t, c)

	g722Codec := &core.Codec{Name: core.CodecG722, ClockRate: 8000}
	pcmuCodec := &core.Codec{Name: core.CodecPCMU, ClockRate: 8000}
	first := core.NewReceiver(c.Medias[0], g722Codec)
	second := core.NewReceiver(c.Medias[0], pcmuCodec)
	noErr(t, c.AddTrack(c.Medias[0], c.Medias[0].Codecs[0], first))
	noErr(t, c.AddTrack(c.Medias[0], c.Medias[0].Codecs[0], second))

	// First speaker sends G.722 until we receive an ADTS frame at 22.05 kHz.
	sentFirst := make(chan struct{})
	go func() {
		defer close(sentFirst)
		for i, pl := range g722SinePackets(440, 12) {
			first.WriteRTP(&rtp.Packet{Header: rtp.Header{Timestamp: uint32(i) * 160, SSRC: 1}, Payload: pl})
			time.Sleep(5 * time.Millisecond)
		}
	}()
	raw1 := p.readRaw(t)
	if !aac.IsADTS(raw1) {
		t.Fatalf("expected ADTS frame, got %x", raw1[:min(len(raw1), 16)])
	}
	eq(t, uint32(22050), aac.ADTSToCodec(raw1).ClockRate)
	<-sentFirst

	// Drain any remaining frames from first speaker, wait past switchTimeout,
	// then second speaker (PCMU/8000) takes over seamlessly on the same session.
	time.Sleep(switchTimeout + 40*time.Millisecond)
	_ = p.udp.SetReadDeadline(time.Now().Add(5 * time.Millisecond))
	for {
		buf := make([]byte, 2048)
		if _, _, err := p.udp.ReadFromUDP(buf); err != nil {
			break
		}
	}

	pcmuFrame := make([]byte, 160) // 20 ms at 8 kHz
	for i := range 12 {
		second.WriteRTP(&rtp.Packet{Header: rtp.Header{Timestamp: uint32(i) * 160, SSRC: 2}, Payload: pcmuFrame})
	}
	raw2 := p.readRaw(t)
	if !aac.IsADTS(raw2) {
		t.Fatalf("expected ADTS frame after speaker switch, got %x", raw2[:min(len(raw2), 16)])
	}
	eq(t, uint32(22050), aac.ADTSToCodec(raw2).ClockRate)
	eq(t, int32(1), p.posts.Load())
}

func TestAACPassthroughCopy(t *testing.T) {
	p := newProtect(t)
	p.setSession(Session{
		URL:          "udp://" + p.udp.LocalAddr().String(),
		Codec:        "aac",
		SamplingRate: 16000,
	})

	c, err := Dial(p.source())
	noErr(t, err)
	startClient(t, c)

	// 1. Raw AAC-LC/16000/1 track is framed directly to ADTS without reencoding.
	rawAAC := aac.ConfigToCodec(aac.EncodeConfig(aac.TypeAACLC, 16000, 1, false))
	tr := core.NewReceiver(c.Medias[0], rawAAC)
	noErr(t, c.AddTrack(c.Medias[0], c.Medias[0].Codecs[2], tr))

	rawAU := []byte{0x21, 0x10, 0x04, 0x60, 0x8c, 0x1c}
	tr.WriteRTP(&rtp.Packet{Header: rtp.Header{Timestamp: 1024, SSRC: 1}, Payload: rawAU})

	raw := p.readRaw(t)
	if !aac.IsADTS(raw) {
		t.Fatalf("expected ADTS frame, got %x", raw)
	}
	eq(t, aac.ADTSHeaderSize+len(rawAU), len(raw))
	eq(t, uint32(16000), aac.ADTSToCodec(raw).ClockRate)

	// 2. RTP AAC-hbr/16000/1 track strips the AU header and frames to ADTS.
	rtpAAC := rawAAC.Clone()
	rtpAAC.PayloadType = 97
	trRTP := core.NewReceiver(c.Medias[0], rtpAAC)
	noErr(t, c.AddTrack(c.Medias[0], c.Medias[0].Codecs[2], trRTP))

	time.Sleep(switchTimeout + 40*time.Millisecond)
	auPayload := make([]byte, 4+len(rawAU))
	binary.BigEndian.PutUint16(auPayload[0:2], 16)                    // 1 AU header (16 bits)
	binary.BigEndian.PutUint16(auPayload[2:4], uint16(len(rawAU))<<3) // 13-bit AU size
	copy(auPayload[4:], rawAU)
	trRTP.WriteRTP(&rtp.Packet{Header: rtp.Header{Version: 2, PayloadType: 97, Timestamp: 2048, SSRC: 2}, Payload: auPayload})

	raw2 := p.readRaw(t)
	if !aac.IsADTS(raw2) {
		t.Fatalf("expected ADTS frame from RTP AAC-hbr, got %x", raw2)
	}
	eq(t, aac.ADTSHeaderSize+len(rawAU), len(raw2))
	eq(t, uint32(16000), aac.ADTSToCodec(raw2).ClockRate)
}
