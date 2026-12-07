package core

import (
	"encoding/json"
	"slices"
	"sync"
	"testing"
	"testing/synctest"
)

func TestSender(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		recv := make(chan *Packet, 3)
		sender := NewSender(nil, &Codec{})
		defer sender.Close()
		sender.Output = func(packet *Packet) { recv <- packet }

		if got := sender.State(); got != "new" {
			t.Fatalf("state = %q, want new", got)
		}
		sender.Start()
		if got := sender.State(); got != "connected" {
			t.Fatalf("state = %q, want connected", got)
		}

		packets := []*Packet{{Payload: []byte{1}}, {Payload: []byte{2}}}
		for _, packet := range packets {
			sender.Input(packet)
		}
		if sender.Packets != 2 || sender.Drops != 0 {
			t.Fatalf("packets = %d, drops = %d; want 2, 0", sender.Packets, sender.Drops)
		}

		sender.Close()
		if got := sender.State(); got != "closed" {
			t.Fatalf("state = %q, want closed", got)
		}
		sender.Input(&Packet{})
		if sender.Packets != 2 || sender.Drops != 1 {
			t.Fatalf("packets = %d, drops = %d; want 2, 1", sender.Packets, sender.Drops)
		}

		synctest.Wait()
		select {
		case <-sender.done:
		default:
			t.Fatal("sender did not finish")
		}
		if got := len(recv); got != len(packets) {
			t.Fatalf("received %d packets, want %d", got, len(packets))
		}
		for i, want := range packets {
			if got := <-recv; got != want {
				t.Fatalf("packet %d = %p, want %p", i, got, want)
			}
		}
	})
}

func TestReceiverReplace(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		codec := &Codec{Name: CodecH264}
		first := NewReceiver(nil, codec)
		second := NewReceiver(nil, codec)
		sender := NewSender(nil, codec)
		defer sender.Close()
		recv := make(chan *Packet, 3)
		sender.Output = func(packet *Packet) { recv <- packet }
		sender.WithParent(first)
		sender.Start()

		p1 := &Packet{Payload: []byte{1}}
		first.Input(p1)
		synctest.Wait()
		select {
		case got := <-recv:
			if got != p1 {
				t.Fatalf("first packet = %p, want %p", got, p1)
			}
		default:
			t.Fatal("first packet not received")
		}

		first.Replace(second)
		first.Close()
		first.Input(&Packet{Payload: []byte{3}})
		p2 := &Packet{Payload: []byte{2}}
		second.Input(p2)
		synctest.Wait()
		select {
		case got := <-recv:
			if got != p2 {
				t.Fatalf("second packet = %p, want %p", got, p2)
			}
		default:
			t.Fatal("replacement receiver did not deliver a packet")
		}

		sender.Close()
		synctest.Wait()
		select {
		case <-sender.done:
		default:
			t.Fatal("sender did not finish")
		}
		if len(recv) != 0 {
			t.Fatal("unexpected packet after receiver replacement")
		}
	})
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
