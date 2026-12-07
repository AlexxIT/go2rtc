package core

import (
	"encoding/json"
	"fmt"
	"slices"
	"sync"
	"testing"
)

func TestSenser(t *testing.T) {
	recv := make(chan *Packet) // blocking receiver

	sender := NewSender(nil, &Codec{})
	sender.Output = func(packet *Packet) {
		recv <- packet
	}
	if got := sender.State(); got != "new" {
		t.Fatalf("sender.State() = %q, want %q", got, "new")
	}

	sender.Start()
	if got := sender.State(); got != "connected" {
		t.Fatalf("sender.State() = %q, want %q", got, "connected")
	}

	sender.Input(&Packet{})
	sender.Input(&Packet{})

	if got := sender.Packets; got != 2 {
		t.Fatalf("sender.Packets = %v, want %v", got, 2)
	}
	if got := sender.Drops; got != 0 {
		t.Fatalf("sender.Drops = %v, want %v", got, 0)
	}

	// important to read one before close
	// because goroutine in Start() can run with nil chan
	// it's OK in real life, but bad for test
	_, ok := <-recv
	if !(ok) {
		t.Fatalf("ok = false, want true")
	}

	sender.Close()
	if got := sender.State(); got != "closed" {
		t.Fatalf("sender.State() = %q, want %q", got, "closed")
	}

	sender.Input(&Packet{})

	if got := sender.Packets; got != 2 {
		t.Fatalf("sender.Packets = %v, want %v", got, 2)
	}
	if got := sender.Drops; got != 1 {
		t.Fatalf("sender.Drops = %v, want %v", got, 1)
	}

	// read 2nd
	_, ok = <-recv
	if !(ok) {
		t.Fatalf("ok = false, want true")
	}

	// read 3rd
	select {
	case <-recv:
		ok = true
	default:
		ok = false
	}
	if ok {
		t.Fatalf("ok = true, want false")
	}
}

type producer struct {
	Medias    []*Media
	Receivers []*Receiver

	id byte
}

func (p *producer) GetMedias() []*Media {
	return p.Medias
}

func (p *producer) GetTrack(_ *Media, codec *Codec) (*Receiver, error) {
	for _, receiver := range p.Receivers {
		if receiver.Codec == codec {
			return receiver, nil
		}
	}
	receiver := NewReceiver(nil, codec)
	p.Receivers = append(p.Receivers, receiver)
	return receiver, nil
}

func (p *producer) Start() error {
	pkt := &Packet{Payload: []byte{p.id}}
	p.Receivers[0].Input(pkt)
	return nil
}

func (p *producer) Stop() error {
	for _, receiver := range p.Receivers {
		receiver.Close()
	}
	return nil
}

type consumer struct {
	Medias  []*Media
	Senders []*Sender

	cache chan byte
}

func (c *consumer) GetMedias() []*Media {
	return c.Medias
}

func (c *consumer) AddTrack(_ *Media, _ *Codec, track *Receiver) error {
	c.cache = make(chan byte, 1)
	sender := NewSender(nil, track.Codec)
	sender.Output = func(packet *Packet) {
		c.cache <- packet.Payload[0]
	}
	sender.HandleRTP(track)
	c.Senders = append(c.Senders, sender)
	return nil
}

func (c *consumer) Stop() error {
	for _, sender := range c.Senders {
		sender.Close()
	}
	return nil
}

func (c *consumer) read() byte {
	return <-c.cache
}

func TestName(t *testing.T) {
	GetProducer := func(b byte) Producer {
		return &producer{
			Medias: []*Media{
				{
					Kind:      KindVideo,
					Direction: DirectionRecvonly,
					Codecs: []*Codec{
						{Name: CodecH264},
					},
				},
			},
			id: b,
		}
	}

	// stage1
	prod1 := GetProducer(1)
	cons2 := &consumer{}

	media1 := prod1.GetMedias()[0]
	track1, _ := prod1.GetTrack(media1, media1.Codecs[0])

	_ = cons2.AddTrack(nil, nil, track1)

	_ = prod1.Start()
	if got := cons2.read(); got != byte(1) {
		t.Fatalf("cons2.read() = %v, want %v", got, byte(1))
	}

	// stage2
	prod2 := GetProducer(2)
	media2 := prod2.GetMedias()[0]
	if want, got := fmt.Sprintf("%p", media1), fmt.Sprintf("%p", media2); got == want {
		t.Fatalf("fmt.Sprintf(\"%%p\", media2) = %q, want different from %q", got, want)
	}
	track2, _ := prod2.GetTrack(media2, media2.Codecs[0])
	track1.Replace(track2)

	_ = prod1.Stop()

	_ = prod2.Start()
	if got := cons2.read(); got != byte(2) {
		t.Fatalf("cons2.read() = %v, want %v", got, byte(2))
	}

	// stage3
	_ = prod2.Stop()
}

func TestReceiverConcurrentGraphAccess(t *testing.T) {
	r := NewReceiver(nil, &Codec{})
	// Keep one sender attached while adding and removing another.
	a := NewSender(nil, r.Codec)
	b := NewSender(nil, r.Codec)
	a.Bind(r)
	defer a.Close()
	defer b.Close()

	var wg sync.WaitGroup
	wg.Add(3)
	go func() {
		defer wg.Done()
		for range 1000 {
			r.Input(&Packet{Payload: []byte{1}})
		}
	}()
	go func() {
		defer wg.Done()
		for range 1000 {
			b.Bind(r)
			b.Node.Close()
		}
	}()
	go func() {
		defer wg.Done()
		for range 1000 {
			_ = r.Senders()
			_, _ = json.Marshal(r)
			_, _ = json.Marshal(a)
			_, _ = json.Marshal(b)
		}
	}()
	wg.Wait()

	if r.Packets != 1000 || r.Bytes != 1000 {
		t.Fatalf("receiver statistics: %d packets, %d bytes", r.Packets, r.Bytes)
	}
	if !slices.Equal(r.children(), []*Node{&a.Node}) {
		t.Fatal("wrong children after concurrent access")
	}
}

func TestSenderConcurrentState(t *testing.T) {
	s := NewSender(nil, &Codec{})
	s.Handler = func(*Packet) {}
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for range 1000 {
			_ = s.State()
		}
		s.Wait()
	}()
	go func() {
		defer wg.Done()
		s.Start()
		s.Close()
	}()
	wg.Wait()
	s.Wait()
	if s.State() != "closed" {
		t.Fatal("sender is not closed")
	}
}
