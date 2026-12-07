package core

import (
	"encoding/json"
	"slices"
	"sync"
	"testing"
)

func TestNodeChildrenSnapshot(t *testing.T) {
	var parent, a, b, c Node
	parent.AppendChild(&a)
	parent.AppendChild(&b)
	snapshot := parent.children()

	parent.RemoveChild(&a)
	parent.AppendChild(&c)

	if !slices.Equal(snapshot, []*Node{&a, &b}) {
		t.Fatal("previous snapshot was modified")
	}
	if !slices.Equal(parent.children(), []*Node{&b, &c}) {
		t.Fatal("wrong children after removal and append")
	}
}

func TestNodeCloseChildren(t *testing.T) {
	var parent, a, b, c Node
	parent.AppendChild(&a)
	parent.AppendChild(&b)
	parent.AppendChild(&c)
	parent.Close()
	if len(parent.children()) != 0 {
		t.Fatal("children left after closing parent")
	}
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

func TestMoveNodeConcurrentGraphAccess(t *testing.T) {
	a := NewReceiver(nil, &Codec{})
	b := NewReceiver(nil, a.Codec)
	s := NewSender(nil, a.Codec)
	s.Bind(a)
	defer s.Close()

	var wg sync.WaitGroup
	wg.Add(3)
	go func() {
		defer wg.Done()
		for range 1000 {
			a.Input(&Packet{})
			b.Input(&Packet{})
		}
	}()
	go func() {
		defer wg.Done()
		for range 1000 {
			a.Replace(b)
			b.Replace(a)
		}
	}()
	go func() {
		defer wg.Done()
		for range 1000 {
			_, _ = json.Marshal(a)
			_, _ = json.Marshal(b)
			_, _ = json.Marshal(s)
			s.RequestKeyframe()
		}
	}()
	wg.Wait()

	if len(b.children()) != 0 || !slices.Equal(a.children(), []*Node{&s.Node}) || s.parent != &a.Node {
		t.Fatal("wrong graph after moving sender")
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
