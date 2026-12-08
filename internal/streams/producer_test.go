package streams

import (
	"encoding/json"
	"testing"

	"github.com/AlexxIT/go2rtc/pkg/core"
)

func TestProducerMarshalJSON(t *testing.T) {
	const source = "ffmpeg:camera#raw=\"test\"\n"
	for _, tt := range []struct {
		name string
		conn core.Producer
		want string
	}{
		{"idle", nil, `{"url":"ffmpeg:camera#raw=\"test\"\n"}`},
		{"empty", &testProducer{}, `{"url":"ffmpeg:camera#raw=\"test\"\n"}`},
		{"active", &testProducer{Connection: core.Connection{Source: "exec:ffmpeg"}}, `{"source":"exec:ffmpeg","url":"ffmpeg:camera#raw=\"test\"\n"}`},
		{"existing", &testProducer{Connection: core.Connection{URL: "rtsp://camera"}}, `{"url":"rtsp://camera"}`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			p := &Producer{url: source, conn: tt.conn}
			b, err := json.Marshal(p)
			if err != nil {
				t.Fatal(err)
			}
			if string(b) != tt.want {
				t.Fatalf("JSON = %s, want %s", b, tt.want)
			}
		})
	}
}

func TestStopUnusedProducer(t *testing.T) {
	codec := &core.Codec{Name: core.CodecPCMU, ClockRate: 8000}
	video := core.NewReceiver(nil, &core.Codec{Name: core.CodecH264, ClockRate: 90000})
	viewer := core.NewSender(nil, video.Codec).WithParent(video)
	defer viewer.Close()

	mic1 := core.NewReceiver(nil, codec)
	mic2 := core.NewReceiver(nil, codec)
	micSender := core.NewSender(nil, codec).WithParent(mic2)
	defer micSender.Close()

	p := &Producer{
		state:     stateStart,
		receivers: []*core.Receiver{video},
		senders:   []*core.Receiver{mic1, mic2},
	}
	s := &Stream{producers: []*Producer{p}}

	// Forget the disconnected microphone while retaining the active one.
	s.stopProducers()
	if len(p.senders) != 1 || p.senders[0] != mic2 {
		t.Fatalf("senders = %v, want only mic2", p.senders)
	}
	if p.state != stateStart {
		t.Fatal("producer stopped with active tracks")
	}

	// A microphone alone must keep the producer running.
	viewer.Close()
	s.stopProducers()
	if p.state != stateStart {
		t.Fatal("producer stopped with active backchannel")
	}

	// Closing the last microphone must stop the producer.
	micSender.Close()
	s.stopProducers()
	if p.state != stateNone || len(p.senders) != 0 {
		t.Fatal("unused producer was not stopped")
	}
}

type testTrackCleanupProducer struct {
	testProducer
	cleanups int
}

func (p *testTrackCleanupProducer) StopUnusedTracks() {
	p.cleanups++
}

func TestStopUnusedTracks(t *testing.T) {
	codec := &core.Codec{Name: core.CodecPCMU, ClockRate: 8000}
	track := core.NewReceiver(nil, codec)
	viewer := core.NewSender(nil, codec).WithParent(track)
	defer viewer.Close()
	conn := &testTrackCleanupProducer{}
	p := &Producer{
		conn:      conn,
		state:     stateStart,
		receivers: []*core.Receiver{track},
	}

	// Cleanup is independent of the existence of backchannel tracks.
	p.stopUnused()
	if conn.cleanups != 1 || p.state != stateStart {
		t.Fatal("cleanup not called for a running receive-only producer")
	}

	mic := core.NewReceiver(nil, codec)
	sender := core.NewSender(nil, codec).WithParent(mic)
	defer sender.Close()
	p.senders = append(p.senders, mic)
	p.stopUnused()
	if conn.cleanups != 2 || len(p.senders) != 1 || p.state != stateStart {
		t.Fatal("cleanup not called with active input tracks")
	}

	mic.Close()
	p.stopUnused()
	if conn.cleanups != 3 || len(p.senders) != 0 || p.state != stateStart {
		t.Fatal("cleanup not called after closing input tracks")
	}
}

func TestStopUnusedProducerWithViewer(t *testing.T) {
	codec := &core.Codec{Name: core.CodecPCMU, ClockRate: 8000}
	track := core.NewReceiver(nil, codec)
	viewer := core.NewSender(nil, codec).WithParent(track)
	defer viewer.Close()

	mic := core.NewReceiver(nil, codec)
	sender := core.NewSender(nil, codec).WithParent(mic)
	sender.Close()

	p := &Producer{
		state:     stateStart,
		receivers: []*core.Receiver{track},
		senders:   []*core.Receiver{mic},
	}
	p.stopUnused()
	if len(p.senders) != 0 {
		t.Fatal("inactive backchannel was not removed")
	}
	if p.state != stateStart {
		t.Fatal("producer stopped with an active viewer")
	}
}
