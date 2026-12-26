package mpegts

import (
	"bytes"
	"sync"
	"testing"
)

func TestMuxerHeader(t *testing.T) {
	m := NewMuxer()
	if got := m.AddTrack(StreamTypeH264, ClockRate); got != uint16(pes0PID) {
		t.Fatalf("m.AddTrack(StreamTypeH264, ClockRate) = %v, want %v", got, uint16(pes0PID))
	}
	if got := m.AddTrack(StreamTypeAAC, 48000); got != uint16(pes0PID+1) {
		t.Fatalf("m.AddTrack(StreamTypeAAC, 48000) = %v, want %v", got, uint16(pes0PID+1))
	}

	d := NewDemuxer()
	_, err := d.ReadPacket(bytes.NewReader(m.GetHeader()))
	if err != nil {
		t.Fatal(err)
	}
	if got := len(d.pes); got != 2 {
		t.Fatalf("len(d.pes) = %v, want %v", got, 2)
	}
	if got := d.pes[pes0PID].StreamType; got != byte(StreamTypeH264) {
		t.Fatalf("d.pes[pes0PID].StreamType = %v, want %v", got, byte(StreamTypeH264))
	}
	if got := d.pes[pes0PID+1].StreamType; got != byte(StreamTypeAAC) {
		t.Fatalf("d.pes[pes0PID+1].StreamType = %v, want %v", got, byte(StreamTypeAAC))
	}
}

// A track can be added after the sender of another track has started,
// e.g. when the audio source of a stream appears later than the video.
func TestMuxerAddTrackWhileWriting(t *testing.T) {
	for range 100 {
		m := NewMuxer()
		pid := m.AddTrack(StreamTypeH264, ClockRate)

		stop := make(chan struct{})
		var wg sync.WaitGroup
		wg.Add(1)
		go func() {
			defer wg.Done()
			for ts := uint32(0); ; ts += 3000 {
				select {
				case <-stop:
					return
				default:
					_ = m.GetPayload(pid, ts, []byte{0, 0, 0, 1, 0x65})
				}
			}
		}()

		m.AddTrack(StreamTypeAAC, 48000)
		_ = m.GetHeader()

		close(stop)
		wg.Wait()
	}
}

func TestMuxerTimestampConversion(t *testing.T) {
	m := NewMuxer()
	pid := m.AddTrack(StreamTypeAAC, 8000)
	for i := range uint32(10) {
		m.GetPayload(pid, i*320, []byte{0xFF})
	}
	if got := m.pes[pid].PTS; got != uint32(9*3600) {
		t.Fatalf("m.pes[pid].PTS = %v, want %v", got, uint32(9*3600))
	}
}

func TestMuxerTimestampWraparound(t *testing.T) {
	m := NewMuxer()
	pid := m.AddTrack(StreamTypeAAC, 8000)
	m.GetPayload(pid, 0xFFFFFFF0, []byte{0xFF})
	m.GetPayload(pid, 0x10, []byte{0xFF})
	if got := m.pes[pid].PTS; got != uint32(360) {
		t.Fatalf("m.pes[pid].PTS = %v, want %v", got, uint32(360))
	}
}

func TestMuxerZeroTimestamp(t *testing.T) {
	m := NewMuxer()
	pid := m.AddTrack(StreamTypeAAC, 8000)
	m.GetPayload(pid, 0, []byte{0xFF})
	m.GetPayload(pid, 320, []byte{0xFF})
	if got := m.pes[pid].PTS; got != uint32(3600) {
		t.Fatalf("m.pes[pid].PTS = %v, want %v", got, uint32(3600))
	}
}

func TestMuxerTimestampRoundingDrift(t *testing.T) {
	m := NewMuxer()
	pid := m.AddTrack(StreamTypeAAC, 44100)
	ts := uint32(0xFFFFF000)
	m.GetPayload(pid, ts, []byte{0xFF})
	for range 44100 {
		ts++
		m.GetPayload(pid, ts, []byte{0xFF})
	}
	if got := m.pes[pid].PTS; got != uint32(90000) {
		t.Fatalf("m.pes[pid].PTS = %v, want %v", got, uint32(90000))
	}
}
