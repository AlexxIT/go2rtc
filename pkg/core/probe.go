package core

import "errors"

// ProbeSize is the maximum probe size in bytes.
// High-bitrate 4K MPEG-TS streams may require more than 1 MiB.
const ProbeSize = 5 * 1024 * 1024 // 5 MiB

// Probe buffers packets received during media discovery for later
// playback in their original order.
// The zero value is ready to use.
type Probe struct {
	packets []*Packet
	size    int
}

// Add appends a packet without copying it.
// It returns an error if the total payload size exceeds ProbeSize.
// The packet must not be modified until it is removed.
func (p *Probe) Add(pkt *Packet) error {
	if len(pkt.Payload) > ProbeSize-p.size {
		return errors.New("probe buffer overflow")
	}

	p.packets = append(p.packets, pkt)
	p.size += len(pkt.Payload)
	return nil
}

// Pop removes and returns the oldest packet,
// or nil if the buffer is empty.
func (p *Probe) Pop() *Packet {
	if len(p.packets) == 0 {
		return nil
	}

	pkt := p.packets[0]
	p.packets[0] = nil // allow GC to reclaim the packet
	p.packets = p.packets[1:]
	p.size -= len(pkt.Payload)

	if len(p.packets) == 0 {
		p.packets = nil // release the backing array
	}

	return pkt
}
