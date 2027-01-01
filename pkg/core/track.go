package core

import (
	"encoding/json"
	"errors"
	"sync/atomic"

	"github.com/pion/rtp"
)

var ErrCantGetTrack = errors.New("can't get track")

type Receiver struct {
	Node

	// Deprecated: should be removed
	Media *Media `json:"-"`
	// Deprecated: should be removed
	ID byte `json:"-"` // Channel for RTSP, PayloadType for MPEG-TS

	Bytes   int `json:"bytes,omitempty"`
	Packets int `json:"packets,omitempty"`

	gop *gopCache // nil if GOPCache is off or the codec is not supported
}

func NewReceiver(media *Media, codec *Codec) *Receiver {
	r := &Receiver{
		Node:  Node{id: NewID(), Codec: codec},
		Media: media,
	}
	if GOPCache {
		r.gop = newGOPCache(codec)
	}
	r.Input = func(packet *Packet) {
		r.mu.Lock()
		r.Bytes += len(packet.Payload)
		r.Packets++
		// Update the cache and read the children under one lock, so a sender
		// attached with ReplayGOP gets each packet exactly once.
		if r.gop != nil {
			r.gop.add(packet)
		}
		childs := r.childs
		r.mu.Unlock()

		for _, child := range childs {
			child.Input(packet)
		}
	}
	return r
}

// Deprecated: should be removed
func (r *Receiver) WriteRTP(packet *rtp.Packet) {
	r.Input(packet)
}

// Deprecated: should be removed
func (r *Receiver) Senders() []*Sender {
	if len(r.children()) > 0 {
		return []*Sender{{}}
	} else {
		return nil
	}
}

// Deprecated: should be removed
func (r *Receiver) Replace(target *Receiver) {
	MoveNode(&target.Node, &r.Node)
}

func (r *Receiver) Close() {
	r.Node.Close()
}

type Sender struct {
	Node

	// Deprecated:
	Media *Media `json:"-"`
	// Deprecated:
	Handler HandlerFunc `json:"-"`

	Bytes   int `json:"bytes,omitempty"`
	Packets int `json:"packets,omitempty"`
	Drops   int `json:"drops,omitempty"`

	// ReplayGOP asks for the parent's cached GOP (see GOPCache) before live
	// packets. Set it before WithParent. Use it only in consumers that wait
	// for a keyframe: replayed packets are older than live ones.
	ReplayGOP bool `json:"-"`

	buf       chan *Packet
	done      chan struct{}
	replay    []*Packet
	replaying atomic.Bool
}

func NewSender(media *Media, codec *Codec) *Sender {
	var bufSize uint16

	if GetKind(codec.Name) == KindVideo {
		if codec.IsRTP() {
			// in my tests 40Mbit/s 4K-video can generate up to 1500 items
			// for the h264.RTPDepay => RTPPay queue
			bufSize = 4096
		} else {
			bufSize = 64
		}
	} else {
		bufSize = 128
	}

	buf := make(chan *Packet, bufSize)
	s := &Sender{
		Node:  Node{id: NewID(), Codec: codec},
		Media: media,
		buf:   buf,
	}
	s.Input = func(packet *Packet) {
		s.mu.Lock()
		// unblock write to nil chan - OK, write to closed chan - panic
		select {
		case s.buf <- packet:
			s.Bytes += len(packet.Payload)
			s.Packets++
		default:
			s.Drops++
		}
		s.mu.Unlock()
	}
	s.Output = func(packet *Packet) {
		s.Handler(packet)
	}
	return s
}

// Deprecated: should be removed
func (s *Sender) HandleRTP(parent *Receiver) {
	s.WithParent(parent)
	s.Start()
}

// Deprecated: should be removed
func (s *Sender) Bind(parent *Receiver) {
	s.WithParent(parent)
}

func (s *Sender) WithParent(parent *Receiver) *Sender {
	if !s.ReplayGOP {
		s.Node.WithParent(&parent.Node)
		return s
	}

	// Take the snapshot and join the children under one lock: every packet is
	// either in the snapshot or delivered live, never both and never neither.
	parent.mu.Lock()
	var replay []*Packet
	if parent.gop != nil {
		replay = parent.gop.snapshot()
	}
	parent.childs = append(parent.childs, &s.Node)
	parent.mu.Unlock()

	s.mu.Lock()
	s.parent = &parent.Node
	s.replay = replay
	for _, packet := range replay {
		s.Bytes += len(packet.Payload)
		s.Packets++
	}
	s.mu.Unlock()
	return s
}

// Replaying reports whether the sender is passing cached packets to Output.
// Output calls are serial, so this is exact when called from Output.
func (s *Sender) Replaying() bool {
	return s.replaying.Load()
}

func (s *Sender) Start() {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.buf == nil || s.done != nil {
		return
	}
	s.done = make(chan struct{})

	replay := s.replay
	s.replay = nil

	// pass buf directly so that it's impossible for buf to be nil
	go func(buf chan *Packet) {
		// The replay comes first: live packets wait in buf meanwhile.
		if len(replay) > 0 {
			s.replaying.Store(true)
			for _, packet := range replay {
				s.Output(packet)
			}
			s.replaying.Store(false)
		}
		for packet := range buf {
			s.Output(packet)
		}
		close(s.done)
	}(s.buf)
}

func (s *Sender) Wait() {
	s.mu.Lock()
	done := s.done
	s.mu.Unlock()

	if done != nil {
		<-done
	}
}

func (s *Sender) State() string {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.buf == nil {
		return "closed"
	}
	if s.done == nil {
		return "new"
	}
	return "connected"
}

func (s *Sender) Close() {
	// close buffer if exists
	s.mu.Lock()
	if s.buf != nil {
		close(s.buf) // exit from for range loop
		s.buf = nil  // prevent writing to closed chan
	}
	s.mu.Unlock()

	s.Node.Close()
}

func (r *Receiver) MarshalJSON() ([]byte, error) {
	r.mu.Lock()
	v := struct {
		ID      uint32   `json:"id"`
		Codec   *Codec   `json:"codec"`
		Childs  []uint32 `json:"childs,omitempty"`
		Bytes   int      `json:"bytes,omitempty"`
		Packets int      `json:"packets,omitempty"`
	}{
		ID:      r.Node.id,
		Codec:   r.Node.Codec,
		Bytes:   r.Bytes,
		Packets: r.Packets,
	}
	for _, child := range r.childs {
		v.Childs = append(v.Childs, child.id)
	}
	r.mu.Unlock()
	return json.Marshal(v)
}

func (s *Sender) MarshalJSON() ([]byte, error) {
	s.mu.Lock()
	v := struct {
		ID      uint32 `json:"id"`
		Codec   *Codec `json:"codec"`
		Parent  uint32 `json:"parent,omitempty"`
		Bytes   int    `json:"bytes,omitempty"`
		Packets int    `json:"packets,omitempty"`
		Drops   int    `json:"drops,omitempty"`
	}{
		ID:      s.Node.id,
		Codec:   s.Node.Codec,
		Bytes:   s.Bytes,
		Packets: s.Packets,
		Drops:   s.Drops,
	}
	if s.parent != nil {
		v.Parent = s.parent.id
	}
	s.mu.Unlock()
	return json.Marshal(v)
}
