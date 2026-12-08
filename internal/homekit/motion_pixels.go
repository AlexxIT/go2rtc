package homekit

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"os/exec"
	"time"

	"github.com/AlexxIT/go2rtc/internal/streams"
	"github.com/AlexxIT/go2rtc/pkg/mpegts"
	"github.com/rs/zerolog"
)

const (
	pixelFrameWidth    = 320
	pixelFrameHeight   = 192
	pixelFrameSize     = pixelFrameWidth * pixelFrameHeight
	pixelMotionHistory = 3 // 600 ms at 5 fps.
	pixelMotionWindow  = 32
	pixelMotionStep    = pixelMotionWindow / 2
)

var pixelMotionArgs = []string{
	"-hide_banner", "-loglevel", "error", "-nostdin",
	"-threads", "1", "-f", "mpegts", "-analyzeduration", "1000000", "-i", "pipe:0",
	"-map", "0:v:0", "-an", "-sn", "-dn", "-filter_threads", "1",
	"-vf", fmt.Sprintf("fps=5,scale=%d:%d:flags=area,format=gray", pixelFrameWidth, pixelFrameHeight),
	"-c:v", "rawvideo", "-threads", "1", "-f", "rawvideo", "pipe:1",
}

// Compare the latest and a slightly older frame, so slow movement can
// accumulate without permanently treating a stationary foreground as motion.
type pixelMotionDetector struct {
	frames  [pixelMotionHistory][pixelFrameSize]byte
	sign    [pixelFrameSize]int8
	clean   [pixelFrameSize]byte
	samples int
	next    int
}

func (d *pixelMotionDetector) score(frame []byte) float64 {
	var score float64
	if d.samples > 0 {
		prev := (d.next + pixelMotionHistory - 1) % pixelMotionHistory
		score = d.compare(d.frames[prev][:], frame)
		if d.samples == pixelMotionHistory {
			score = max(score, d.compare(d.frames[d.next][:], frame))
		}
	}
	copy(d.frames[d.next][:], frame)
	d.next = (d.next + 1) % pixelMotionHistory
	d.samples = min(d.samples+1, pixelMotionHistory)
	return score
}

func (d *pixelMotionDetector) compare(prev, frame []byte) float64 {
	var hist [511]int
	for i, b := range frame {
		hist[int(b)-int(prev[i])+255]++
	}
	var total, median int
	for k, n := range hist {
		total += n
		if total > len(frame)/2 {
			median = k - 255
			break
		}
	}
	for i, b := range frame {
		diff := int(b) - int(prev[i]) - median
		switch {
		case diff > 18:
			d.sign[i] = 1
		case diff < -18:
			d.sign[i] = -1
		default:
			d.sign[i] = 0
		}
	}

	// Require same-sign changes in at least two direct neighbors. One noisy
	// pixel, a hot pixel, or scattered compression noise should not count.
	var changed int
	for i, sign := range d.sign {
		d.clean[i] = 0
		if sign == 0 {
			continue
		}
		x := i % pixelFrameWidth
		var neighbors int
		if x > 0 && d.sign[i-1] == sign {
			neighbors++
		}
		if x+1 < pixelFrameWidth && d.sign[i+1] == sign {
			neighbors++
		}
		if i >= pixelFrameWidth && d.sign[i-pixelFrameWidth] == sign {
			neighbors++
		}
		if i+pixelFrameWidth < pixelFrameSize && d.sign[i+pixelFrameWidth] == sign {
			neighbors++
		}
		if neighbors >= 2 {
			d.clean[i] = 1
			changed++
		}
	}

	// Keep the full-frame threshold and add a stricter local test; the
	// overlapping windows keep a small subject detectable at tile boundaries.
	var peak int
	for y := 0; y+pixelMotionWindow <= pixelFrameHeight; y += pixelMotionStep {
		for x := 0; x+pixelMotionWindow <= pixelFrameWidth; x += pixelMotionStep {
			var local int
			for row := y; row < y+pixelMotionWindow; row++ {
				start := row*pixelFrameWidth + x
				for _, value := range d.clean[start : start+pixelMotionWindow] {
					local += int(value)
				}
			}
			peak = max(peak, local)
		}
	}
	return max(float64(changed)/pixelFrameSize, float64(peak)/(4*pixelMotionWindow*pixelMotionWindow))
}

type pixelMotionState struct {
	threshold float64
	hold      time.Duration
	hits      int
	active    bool
	until     time.Time
}

func (s *pixelMotionState) sample(now time.Time, score float64) (changed bool) {
	if score >= s.threshold {
		s.hits++
		if s.hits >= 2 {
			s.hits = 2
			s.until = now.Add(s.hold)
			if !s.active {
				s.active = true
				return true
			}
		}
	} else {
		s.hits = 0
	}
	if s.active && !now.Before(s.until) {
		s.active = false
		return true
	}
	return false
}

func startPixelMotionWatcher(stream *streams.Stream, bin string, threshold float64, hold time.Duration, notify func(bool), log zerolog.Logger) {
	if !(threshold > 0) || threshold > 1 || math.IsNaN(threshold) {
		threshold = 0.015
	}
	if hold <= 0 {
		hold = 15 * time.Second
	}
	path, err := exec.LookPath(bin)
	if err != nil {
		log.Warn().Msg("[homekit] pixel motion requires FFmpeg")
		return
	}
	go func() {
		for {
			err := runPixelMotion(context.Background(), stream, path, pixelMotionState{threshold: threshold, hold: hold}, notify, log)
			log.Warn().Err(err).Msg("[homekit] pixel motion stopped; retrying in 5s")
			time.Sleep(5 * time.Second)
		}
	}()
}

func runPixelMotion(parent context.Context, stream *streams.Stream, bin string, state pixelMotionState, notify func(bool), log zerolog.Logger) error {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, pixelMotionArgs...)
	input, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	defer input.Close()
	output, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	defer output.Close()
	if err := cmd.Start(); err != nil {
		return err
	}
	defer func() {
		cancel()
		_ = cmd.Wait()
	}()
	idle := time.AfterFunc(15*time.Second, cancel)
	defer idle.Stop()

	consumer := mpegts.NewConsumer()
	consumer.Medias = consumer.Medias[:1] // Video only; never consume audio.
	if err := stream.AddConsumer(consumer); err != nil {
		return errors.New("no H.264/H.265 motion stream")
	}
	fed := make(chan struct{})
	go func() {
		defer close(fed)
		defer input.Close()
		_, _ = consumer.WriteTo(input)
	}()
	defer func() {
		_ = input.Close() // Unblock a pending pipe write before removing the consumer.
		stream.RemoveConsumer(consumer)
		<-fed
		if state.active {
			notify(false)
		}
	}()

	detector := &pixelMotionDetector{}
	current := make([]byte, pixelFrameSize)
	if _, err := io.ReadFull(output, current); err != nil {
		return err
	}
	detector.score(current)
	log.Info().Float64("threshold", state.threshold).Int("analysis_width", pixelFrameWidth).Int("analysis_height", pixelFrameHeight).Msg("[homekit] pixel motion ready")
	for {
		idle.Reset(15 * time.Second)
		if _, err := io.ReadFull(output, current); err != nil {
			return err
		}
		score := detector.score(current)
		if state.sample(time.Now(), score) {
			log.Debug().Float64("score", score).Bool("active", state.active).Msg("[homekit] pixel motion")
			notify(state.active)
		}
	}
}
