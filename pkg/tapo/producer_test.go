package tapo

import (
	"fmt"
	"io"
	"net"
	"sync"
	"testing"
	"time"

	"github.com/AlexxIT/go2rtc/pkg/aac"
	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/mpegts"
)

type readSignalConn struct {
	net.Conn
	reading chan struct{}
	once    sync.Once
}

func (c *readSignalConn) Read(p []byte) (int, error) {
	c.once.Do(func() { close(c.reading) })
	return c.Conn.Read(p)
}

// https://github.com/AlexxIT/go2rtc/issues/2690
func TestGetTrackAfterStart(t *testing.T) {
	conn, camera := net.Pipe()
	wire := &readSignalConn{Conn: conn, reading: make(chan struct{})}
	cameraDone := make(chan struct{})
	go func() {
		defer close(cameraDone)
		_, _ = io.Copy(io.Discard, camera) // reads requests, never answers
	}()

	// Producer started for the backchannel only: Handle owns conn1, session1 is empty.
	client := &Client{conn1: wire}
	startDone := make(chan struct{})
	go func() {
		defer close(startDone)
		_ = client.Start()
	}()
	t.Cleanup(func() {
		_ = conn.Close()
		_ = camera.Close()
		select {
		case <-startDone:
		case <-time.After(time.Second):
			t.Error("Start did not exit after closing the connection")
		}
		<-cameraDone
	})

	select {
	case <-wire.reading:
	case <-time.After(time.Second):
		t.Fatal("Handle did not start reading")
	}

	media := client.GetMedias()[0]
	done := make(chan error, 1)
	go func() {
		_, err := client.GetTrack(media, media.Codecs[0])
		done <- err
	}()

	select {
	case err := <-done:
		if err == nil {
			t.Fatal("GetTrack succeeded after Start")
		}
	case <-time.After(time.Second):
		t.Fatal("GetTrack blocked on conn1 while Handle is reading it")
	}
}

// fakeCamera answers the stream request and then sends MPEG-TS parts
// with tracks of the given stream types until the connection closes.
// With lateAudio the first PMT has only the first (video) track,
// like Tapo C840 that adds the audio track in a later PMT.
func fakeCamera(camera net.Conn, lateAudio bool, streamTypes ...byte) {
	buf := make([]byte, 4096)
	if _, err := camera.Read(buf); err != nil { // stream request
		return
	}

	reply := `{"type":"response","seq":1,"params":{"error_code":0,"session_id":"1"}}`
	_, _ = fmt.Fprintf(camera, "----device-stream-boundary--\r\nContent-Type: application/json\r\nContent-Length: %d\r\n\r\n%s\r\n", len(reply), reply)

	muxer := mpegts.NewMuxer()
	pids := make([]uint16, len(streamTypes))
	for i, streamType := range streamTypes {
		if i == 0 || !lateAudio {
			pids[i] = muxer.AddTrack(streamType, 90000)
		}
	}

	for ts := uint32(0); ; ts += 3000 {
		body := muxer.GetHeader()
		if lateAudio && ts == 3000 {
			for i := 1; i < len(streamTypes); i++ {
				pids[i] = muxer.AddTrack(streamTypes[i], 90000)
			}
			body = muxer.GetHeader()
		}
		for i, streamType := range streamTypes {
			if pids[i] == 0 {
				continue
			}
			payload := fakePayload(streamType)
			if lateAudio && ts == 0 {
				// Tapo C840: the first timestamps can go back
				body = append(body, muxer.GetPayload(pids[i], 1800, payload)...)
				body = append(body, muxer.GetPayload(pids[i], 0, payload)...)
			}
			body = append(body, muxer.GetPayload(pids[i], ts, payload)...)
			body = append(body, muxer.GetPayload(pids[i], ts+1500, payload)...)
		}
		if _, err := fmt.Fprintf(camera, "----device-stream-boundary--\r\nContent-Type: video/mp2t\r\nContent-Length: %d\r\n\r\n%s\r\n", len(body), body); err != nil {
			return
		}
	}
}

func fakePayload(streamType byte) []byte {
	switch streamType {
	case mpegts.StreamTypeH264, mpegts.StreamTypeH265:
		return []byte{0, 0, 0, 4, 0x26, 0x01, 0xAA, 0xBB} // AVCC: 4-byte size + NAL unit
	case mpegts.StreamTypeAAC:
		codec := aac.ConfigToCodec(aac.EncodeConfig(aac.TypeAACLC, 16000, 1, false))
		frame := append(aac.CodecToADTS(codec), 0x21, 0x10, 0x04, 0x60)
		aac.WriteADTSSize(frame, uint16(len(frame)))
		return frame
	}
	return []byte{0xD5, 0xD5, 0xD5, 0xD5} // PCMA, PCMU or Opus data
}

func newTestClient(t *testing.T, lateAudio bool, streamTypes ...byte) *Client {
	conn, camera := net.Pipe()
	go fakeCamera(camera, lateAudio, streamTypes...)
	t.Cleanup(func() {
		_ = conn.Close()
		_ = camera.Close()
	})

	return &Client{
		conn1:       conn,
		Backchannel: true,
		request:     `{"params":{"preview":{}},"method":"get"}`,
		decrypt:     func(b []byte) ([]byte, error) { return b, nil },
	}
}

// https://github.com/AlexxIT/go2rtc/issues/2226
func TestProbeCodecs(t *testing.T) {
	for _, test := range []struct {
		name        string
		lateAudio   bool
		streamTypes []byte
		video       string
		audio       string
		audioType   byte
	}{
		{"H264+PCMA", false, []byte{mpegts.StreamTypeH264, mpegts.StreamTypePCMATapo}, "H264", "PCMA/8000", mpegts.StreamTypePCMATapo},
		{"H264+PCMU", false, []byte{mpegts.StreamTypeH264, mpegts.StreamTypePCMUTapo}, "H264", "PCMA/8000", mpegts.StreamTypePCMATapo},
		{"H265+AAC", false, []byte{mpegts.StreamTypeH265, mpegts.StreamTypeAAC}, "H265", "MPEG4-GENERIC/16000/1", mpegts.StreamTypeAAC},
		{"H265+Opus", false, []byte{mpegts.StreamTypeH265, mpegts.StreamTypePrivateOPUS}, "H265", "OPUS/48000/2", mpegts.StreamTypePrivateOPUS},
		{"H265+late AAC", true, []byte{mpegts.StreamTypeH265, mpegts.StreamTypeAAC}, "H265", "MPEG4-GENERIC/16000/1", mpegts.StreamTypeAAC},
		{"H264+late PCMU", true, []byte{mpegts.StreamTypeH264, mpegts.StreamTypePCMUTapo}, "H264", "PCMA/8000", mpegts.StreamTypePCMATapo},
		{"H265 without audio", false, []byte{mpegts.StreamTypeH265}, "H265", "", 0},
	} {
		t.Run(test.name, func(t *testing.T) {
			client := newTestClient(t, test.lateAudio, test.streamTypes...)

			var video, audio *core.Media
			for _, media := range client.GetMedias() {
				switch {
				case media.Kind == core.KindVideo:
					video = media
				case media.Direction == core.DirectionRecvonly:
					audio = media
				}
			}

			if video == nil || video.Codecs[0].String() != test.video {
				t.Fatalf("video: %v", video)
			}
			if test.audio == "" {
				if audio != nil {
					t.Fatalf("audio: %v", audio)
				}
			} else if audio == nil || audio.Codecs[0].String() != test.audio {
				t.Fatalf("audio: %v, want %s", audio, test.audio)
			}

			track, err := client.GetTrack(video, video.Codecs[0])
			if err != nil {
				t.Fatal(err)
			}
			if track.ID != test.streamTypes[0] {
				t.Fatalf("video track ID: %x", track.ID)
			}

			if audio != nil {
				track, err = client.GetTrack(audio, audio.Codecs[0])
				if err != nil {
					t.Fatal(err)
				}
				if track.ID != test.audioType {
					t.Fatalf("audio track ID: %x", track.ID)
				}
			}

			// packets read during the probe are kept for Handle
			pkt := client.packets.Pop()
			if pkt == nil {
				if pkt, err = client.readPacket(); err != nil {
					t.Fatal(err)
				}
			}
			if pkt.PayloadType != test.streamTypes[0] && pkt.PayloadType != test.audioType {
				t.Fatalf("packet type: %x", pkt.PayloadType)
			}
		})
	}
}

// Privacy mode: the camera answers the stream request but sends nothing.
func TestProbePrivacyMode(t *testing.T) {
	probeTimeout = 100 * time.Millisecond
	t.Cleanup(func() { probeTimeout = core.ProbeTimeout })

	conn, camera := net.Pipe()
	t.Cleanup(func() {
		_ = conn.Close()
		_ = camera.Close()
	})
	go func() {
		buf := make([]byte, 4096)
		if _, err := camera.Read(buf); err != nil {
			return
		}
		reply := `{"type":"response","seq":1,"params":{"error_code":0,"session_id":"1"}}`
		_, _ = fmt.Fprintf(camera, "----device-stream-boundary--\r\nContent-Type: application/json\r\nContent-Length: %d\r\n\r\n%s\r\n", len(reply), reply)
		_, _ = io.Copy(io.Discard, camera)
	}()

	client := &Client{
		conn1:       conn,
		Backchannel: true,
		request:     `{"params":{"preview":{}},"method":"get"}`,
		decrypt:     func(b []byte) ([]byte, error) { return b, nil },
	}

	// only the backchannel, so the stream uses the next source for video and audio
	medias := client.GetMedias()
	if len(medias) != 1 || medias[0].Direction != core.DirectionSendonly {
		t.Fatalf("medias: %v", medias)
	}
}
