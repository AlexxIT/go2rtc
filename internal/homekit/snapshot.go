package homekit

import (
	"context"
	"errors"
	"net/url"
	"strconv"
	"sync"
	"time"

	"github.com/AlexxIT/go2rtc/internal/mjpeg"
	"github.com/AlexxIT/go2rtc/internal/streams"
)

const snapshotMaxWait = 6 * time.Second
const snapshotCacheTTL = 3 * time.Second

type snapshotSize struct{ width, height int }
type snapshotResult struct {
	size snapshotSize
	jpeg []byte
	err  error
	at   time.Time
	done chan struct{}
}

// Per camera: one JPEG and at most one capture/transcode in flight.
type go2rtcSnapshotProvider struct {
	mu      sync.Mutex
	cached  *snapshotResult
	pending *snapshotResult
	render  func(string, snapshotSize, []byte) ([]byte, error) // test seam
}

func (s *go2rtcSnapshotProvider) GetSnapshot(streamName string, width, height int) ([]byte, error) {
	return s.GetSnapshotFromH264(streamName, width, height, nil)
}

func (s *go2rtcSnapshotProvider) GetSnapshotFromH264(streamName string, width, height int, keyframe []byte) ([]byte, error) {
	size := snapshotSize{width, height}
	if width < 1 || height < 1 || width > 4096 || height > 4096 || width*height > 9_000_000 {
		return nil, errors.New("invalid HomeKit snapshot size")
	}
	s.mu.Lock()
	if hit := s.cached; hit != nil && hit.size == size && time.Since(hit.at) < snapshotCacheTTL {
		s.mu.Unlock()
		return hit.jpeg, nil
	}
	p := s.pending
	if p == nil {
		p = &snapshotResult{size: size, done: make(chan struct{})}
		s.pending = p
		render := s.render
		if render == nil {
			render = renderSnapshot
		}
		go func() {
			p.jpeg, p.err = render(streamName, size, keyframe)
			p.at = time.Now()
			s.mu.Lock()
			if p.err == nil && len(p.jpeg) != 0 && len(p.jpeg) <= 2<<20 {
				s.cached = p
			} else if p.err == nil {
				p.jpeg, p.err = nil, errors.New("invalid HomeKit snapshot result")
			}
			s.pending = nil
			close(p.done)
			s.mu.Unlock()
		}()
	} else if p.size != size {
		s.mu.Unlock()
		return nil, errors.New("another HomeKit snapshot size is in progress")
	}
	s.mu.Unlock()

	timer := time.NewTimer(snapshotMaxWait)
	defer timer.Stop()
	select {
	case <-p.done:
		return p.jpeg, p.err
	case <-timer.C:
		return nil, errors.New("HomeKit snapshot not ready")
	}
}

func renderSnapshot(streamName string, size snapshotSize, keyframe []byte) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), snapshotMaxWait)
	defer cancel()
	query := url.Values{
		"width":  {strconv.Itoa(size.width)},
		"height": {strconv.Itoa(size.height)},
	}
	return mjpeg.CaptureJPEG(ctx, streams.Get(streamName), nil, query, keyframe)
}
