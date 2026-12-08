package homekit

import (
	"testing"
	"time"
)

func fillMotionFrame(value byte) []byte {
	frame := make([]byte, pixelFrameSize)
	for i := range frame {
		frame[i] = value
	}
	return frame
}

func setMotionPatch(frame []byte, x, y, w, h int, value byte) {
	for dy := 0; dy < h; dy++ {
		for dx := 0; dx < w; dx++ {
			frame[(y+dy)*pixelFrameWidth+x+dx] = value
		}
	}
}

func TestPixelMotionScore(t *testing.T) {
	d := &pixelMotionDetector{}
	prev, next := fillMotionFrame(100), fillMotionFrame(125)
	if score := d.compare(prev, next); score != 0 {
		t.Fatalf("global brightness shift triggered motion: %v", score)
	}
	for y := 0; y < pixelFrameHeight; y += 3 {
		for x := 0; x < pixelFrameWidth; x += 3 {
			next[y*pixelFrameWidth+x] = 190
		}
	}
	if score := d.compare(prev, next); score != 0 {
		t.Fatalf("isolated noise triggered motion: %v", score)
	}
	next = fillMotionFrame(125)
	setMotionPatch(next, 28, 28, 8, 8, 185)
	if score := d.compare(prev, next); score < 0.015 {
		t.Fatalf("small motion across a window boundary was missed: %v", score)
	}
}

func TestPixelMotionSlowMovementAndSettling(t *testing.T) {
	d := &pixelMotionDetector{}
	d.score(fillMotionFrame(100))
	for _, v := range []byte{108, 116} {
		f := fillMotionFrame(100)
		setMotionPatch(f, 290, 175, 10, 10, v)
		if score := d.score(f); score != 0 {
			t.Fatalf("weak change triggered on its own: %v", score)
		}
	}
	f := fillMotionFrame(100)
	setMotionPatch(f, 290, 175, 10, 10, 124)
	if score := d.score(f); score < 0.015 {
		t.Fatalf("slow coherent motion was missed: %v", score)
	}
	for i := 0; i < pixelMotionHistory; i++ {
		d.score(f)
	}
	if score := d.score(f); score != 0 {
		t.Fatalf("stationary new background still triggers motion: %v", score)
	}
}

func TestPixelMotionHold(t *testing.T) {
	now := time.Unix(0, 0)
	s := pixelMotionState{threshold: 0.015, hold: 15 * time.Second}
	if s.sample(now, 0.03) || s.sample(now, 0) || s.sample(now, 0.03) {
		t.Fatal("single changed frame should not trigger")
	}
	if !s.sample(now.Add(time.Second), 0.03) || !s.active {
		t.Fatal("sustained motion should turn on")
	}
	if s.sample(now.Add(10*time.Second), 0) || !s.active {
		t.Fatal("motion cleared before the hold time")
	}
	if !s.sample(now.Add(16*time.Second), 0) || s.active {
		t.Fatal("expired motion did not clear")
	}
}
