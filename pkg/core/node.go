package core

import (
	"slices"
	"sync"

	"github.com/pion/rtp"
)

//type Packet struct {
//	Payload     []byte
//	Timestamp   uint32 // PTS if DTS == 0 else DTS
//	Composition uint32 // CTS = PTS-DTS (for support B-frames)
//	Sequence    uint16
//}

type Packet = rtp.Packet

// HandlerFunc - process input packets (just like http.HandlerFunc)
type HandlerFunc func(packet *Packet)

// Filter - a decorator for any HandlerFunc
type Filter func(handler HandlerFunc) HandlerFunc

// Node - Receiver or Sender or Filter (transform)
type Node struct {
	Codec  *Codec
	Input  HandlerFunc
	Output HandlerFunc

	id       uint32
	childs   []*Node
	parent   *Node
	keyframe func()

	mu sync.Mutex
}

func (n *Node) WithParent(parent *Node) *Node {
	parent.AppendChild(n)
	return n
}

func (n *Node) AppendChild(child *Node) {
	child.mu.Lock()
	parent := child.parent
	child.mu.Unlock()

	// a node has a single parent, so a reused backchannel sender must leave its old source
	if parent != nil && parent != n {
		parent.RemoveChild(child)
	}

	n.mu.Lock()
	n.childs = append(n.childs, child)
	n.mu.Unlock()

	child.mu.Lock()
	child.parent = n
	child.mu.Unlock()
}

func (n *Node) RemoveChild(child *Node) {
	n.mu.Lock()
	for i, ch := range n.childs {
		if ch == child {
			// Preserve the slice used by concurrent readers.
			n.childs = slices.Delete(slices.Clone(n.childs), i, i+1)
			break
		}
	}
	n.mu.Unlock()
}

// children returns a snapshot. Existing elements must not be modified.
func (n *Node) children() []*Node {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.childs
}

// HasParent reports whether this node is still attached to its parent.
// Closing a node removes it from the parent's children, but leaves n.parent set.
func (n *Node) HasParent() bool {
	n.mu.Lock()
	parent := n.parent
	n.mu.Unlock()

	return parent != nil && slices.Contains(parent.children(), n)
}

func (n *Node) Close() {
	n.mu.Lock()
	parent, childs := n.parent, n.childs
	n.mu.Unlock()

	if parent != nil {
		parent.RemoveChild(n)

		if len(parent.children()) == 0 {
			parent.Close()
		}
	} else {
		for _, child := range childs {
			child.Close()
		}
	}
}

func MoveNode(dst, src *Node) {
	src.mu.Lock()
	childs := src.childs
	src.childs = nil
	src.mu.Unlock()

	dst.mu.Lock()
	dst.childs = childs
	dst.mu.Unlock()

	for _, child := range childs {
		child.mu.Lock()
		child.parent = dst
		child.mu.Unlock()
	}
}

// OnKeyframe sets the handler that asks the source of this node for a keyframe.
// The handler is called from RequestKeyframe and must not block.
func (n *Node) OnKeyframe(handler func()) {
	n.mu.Lock()
	n.keyframe = handler
	n.mu.Unlock()
}

// RequestKeyframe calls the keyframe handler of this node or of the nearest
// parent that has one. Without a handler it does nothing.
func (n *Node) RequestKeyframe() {
	for n != nil {
		n.mu.Lock()
		handler, parent := n.keyframe, n.parent
		n.mu.Unlock()

		if handler != nil {
			go handler()
			return
		}
		n = parent
	}
}
