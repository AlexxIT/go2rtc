package core

import "testing"

func TestProbe(t *testing.T) {
	var p Probe
	first := &Packet{Payload: []byte{1, 2}}
	second := &Packet{Payload: []byte{3}}
	if p.Pop() != nil {
		t.Fatal("empty probe returned a packet")
	}
	if err := p.Add(first); err != nil {
		t.Fatal(err)
	}
	if err := p.Add(second); err != nil {
		t.Fatal(err)
	}
	if p.Pop() != first || p.Pop() != second || p.Pop() != nil {
		t.Fatal("packets were not returned in FIFO order")
	}
	if p.packets != nil || p.size != 0 {
		t.Fatal("probe retained drained packets")
	}
}

func TestProbeOverflow(t *testing.T) {
	var p Probe
	pkt := &Packet{Payload: make([]byte, ProbeSize)}
	if err := p.Add(pkt); err != nil {
		t.Fatal(err)
	}
	if err := p.Add(&Packet{Payload: []byte{1}}); err == nil {
		t.Fatal("probe exceeded its size limit")
	}
	if p.Pop() != pkt || p.Pop() != nil {
		t.Fatal("overflow changed the queue")
	}
}
