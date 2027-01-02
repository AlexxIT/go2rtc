package webospip

import (
	"context"
	"sync"
	"time"
)

// soundDemand owns at most one worker. Valid activity requests renew demand.
type soundDemand struct {
	mu       sync.Mutex
	idle     time.Duration
	run      func(context.Context)
	deadline time.Time
	running  bool
}

func newSoundDemand(idle time.Duration, run func(context.Context)) *soundDemand {
	return &soundDemand{idle: idle, run: run}
}

func (d *soundDemand) touch() {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.deadline = time.Now().Add(d.idle)
	if !d.running {
		d.running = true
		go d.loop()
	}
}

func (d *soundDemand) loop() {
	for {
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan struct{})
		go func() { defer close(done); d.run(ctx) }()
		for {
			d.mu.Lock()
			remaining := time.Until(d.deadline)
			if remaining <= 0 {
				// Serialize expiry with touch: a renewed deadline must not
				// be lost between checking it and cancelling the worker.
				cancel()
				d.mu.Unlock()
				break
			}
			d.mu.Unlock()
			timer := time.NewTimer(remaining)
			select {
			case <-timer.C:
			case <-done:
				timer.Stop()
				cancel()
				d.mu.Lock()
				d.running = false
				d.mu.Unlock()
				return
			}
		}
		<-done
		d.mu.Lock()
		if !time.Now().Before(d.deadline) {
			d.running = false
			d.mu.Unlock()
			return
		}
		d.mu.Unlock()
	}
}
