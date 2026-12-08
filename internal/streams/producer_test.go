package streams

import (
	"testing"

	"github.com/AlexxIT/go2rtc/pkg/core"
)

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
