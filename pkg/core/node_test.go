package core

import (
	"encoding/json"
	"slices"
	"sync"
	"testing"
	"time"
)

func requireKeyframe(t *testing.T, calls <-chan struct{}) {
	t.Helper()

	select {
	case <-calls:
	case <-time.After(time.Second):
		t.Fatal("keyframe handler was not called")
	}
}

func TestRequestKeyframe(t *testing.T) {
	calls := make(chan struct{}, 1)
	receiver := NewReceiver(nil, &Codec{})
	receiver.OnKeyframe(func() { calls <- struct{}{} })

	sender := NewSender(nil, &Codec{})
	sender.Bind(receiver)

	sender.RequestKeyframe()
	requireKeyframe(t, calls)
}

func TestRequestKeyframeNoHandler(t *testing.T) {
	receiver := NewReceiver(nil, &Codec{})
	sender := NewSender(nil, &Codec{})
	sender.Bind(receiver)

	sender.RequestKeyframe() // nothing happens
	(&Node{}).RequestKeyframe()
}

// after the source was replaced (ex. reconnect), requests go to the new source
func TestRequestKeyframeMoveNode(t *testing.T) {
	oldCalls := make(chan struct{}, 1)
	newCalls := make(chan struct{}, 1)
	old := NewReceiver(nil, &Codec{})
	old.OnKeyframe(func() { oldCalls <- struct{}{} })
	track := NewReceiver(nil, &Codec{})
	track.OnKeyframe(func() { newCalls <- struct{}{} })

	sender := NewSender(nil, &Codec{})
	sender.Bind(old)
	old.Replace(track)

	sender.RequestKeyframe()
	requireKeyframe(t, newCalls)
	if got := len(oldCalls); got != 0 {
		t.Fatalf("len(oldCalls) = %v, want %v", got, 0)
	}
}

// requests run in the RTCP goroutine, while other goroutines bind and close
func TestRequestKeyframeConcurrent(t *testing.T) {
	calls := make(chan struct{}, 1000)
	handler := func() { calls <- struct{}{} }
	a := NewReceiver(nil, &Codec{})
	a.OnKeyframe(handler)
	b := NewReceiver(nil, &Codec{})
	b.OnKeyframe(handler)

	sender := NewSender(nil, &Codec{})
	sender.Bind(a)

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for range 1000 {
			sender.RequestKeyframe()
		}
	}()
	go func() {
		defer wg.Done()
		for i := range 1000 {
			if i%2 == 0 {
				MoveNode(&b.Node, &a.Node)
			} else {
				MoveNode(&a.Node, &b.Node)
			}
			a.OnKeyframe(handler)
		}
		sender.Close()
	}()
	wg.Wait()

	for range 1000 {
		requireKeyframe(t, calls)
	}
	if got := len(calls); got != 0 {
		t.Fatalf("len(calls) = %v, want %v", got, 0)
	}
}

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

func TestNodeHasParent(t *testing.T) {
	var parent, other, child Node
	if child.HasParent() {
		t.Fatal("unattached node has a parent")
	}
	parent.AppendChild(&child)
	if !child.HasParent() {
		t.Fatal("attached node has no parent")
	}
	MoveNode(&other, &parent)
	if !child.HasParent() {
		t.Fatal("moved node has no parent")
	}
	other.Close()
	if child.HasParent() {
		t.Fatal("detached node still has a parent")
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

func TestSenderReparent(t *testing.T) {
	codec := &Codec{Name: CodecPCMA, ClockRate: 8000}
	first := NewReceiver(nil, codec)
	second := NewReceiver(nil, codec)

	sender := NewSender(nil, codec)
	sender.HandleRTP(first)
	sender.HandleRTP(second)

	require.Empty(t, first.Senders())
	require.NotEmpty(t, second.Senders())

	// closing the old source must not detach the sender from the new one
	first.Close()
	require.NotEmpty(t, second.Senders())
	require.Equal(t, &second.Node, sender.parent)

	second.Close()
	require.Empty(t, second.Senders())
}
