package stream

import (
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

func TestKeyframeRequests(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := newTestStream(t, Limits{MaxBytes: 3, MaxFrames: 3, MaxDuration: 100})
		s.RequestKeyframe() // Unsupported is a normal condition.
		waiting := subscribe(t, s, 4)

		requests := make(chan time.Time, 10)
		s.SetKeyframeRequester(func() { requests <- time.Now() })
		synctest.Wait()
		start := takeRequest(t, requests)

		s.Publish(Frame{Payload: make([]byte, 4)}, true)
		s.Publish(Frame{Timestamp: 1}, false)
		if len(waiting.queue) != 0 {
			t.Fatal("request or cache overflow resumed dependent delivery")
		}
		time.Sleep(keyframeInterval - time.Millisecond)
		synctest.Wait()
		if len(requests) != 0 {
			t.Fatal("request bypassed source rate limit")
		}
		time.Sleep(time.Millisecond)
		synctest.Wait()
		if elapsed := takeRequest(t, requests).Sub(start); elapsed != keyframeInterval {
			t.Fatalf("coalesced request fired after %v", elapsed)
		}

		late := subscribe(t, s, 4)
		s.Publish(Frame{Timestamp: 2}, true)
		receive(t, waiting, 2)
		receive(t, late, 2)
		s.Invalidate()
		time.Sleep(keyframeInterval)
		synctest.Wait()
		takeRequest(t, requests)
		s.Publish(Frame{Timestamp: 3}, false)
		if len(waiting.queue) != 0 {
			t.Fatal("keyframe request completion resumed delivery")
		}

		// If a usable picture arrives during cooldown, the pending automatic
		// request is redundant. An explicit consumer request still works.
		s.Invalidate()
		s.Publish(Frame{Timestamp: 4}, true)
		time.Sleep(keyframeInterval)
		synctest.Wait()
		if len(requests) != 0 {
			t.Fatal("sent a stale automatic request")
		}
		s.RequestKeyframe()
		synctest.Wait()
		takeRequest(t, requests)
		receive(t, waiting, 4)
	})
}

func TestConcurrentKeyframeRequestAndDelivery(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := newTestStream(t, Limits{MaxBytes: 120, MaxFrames: 120, MaxDuration: 120})
		entered, release := make(chan struct{}), make(chan struct{})
		requests := make(chan time.Time, 3)
		s.SetKeyframeRequester(func() {
			requests <- time.Now()
			select {
			case <-entered:
			default:
				close(entered)
				<-release
				s.RequestKeyframe() // Reentrant requests are coalesced.
			}
		})
		s.RequestKeyframe()
		<-entered
		var wg sync.WaitGroup
		wg.Go(func() {
			for ts := uint32(0); ts < 100; ts++ {
				s.Publish(Frame{Timestamp: ts}, ts%10 == 0)
			}
		})
		wg.Go(func() {
			for range 30 {
				c, err := s.Subscribe(100)
				if err != nil {
					t.Error(err)
					return
				}
				s.RequestKeyframe()
				c.Close()
			}
		})
		wg.Go(func() {
			for range 30 {
				s.Invalidate()
			}
		})
		wg.Wait()
		late := subscribe(t, s, 1)
		s.Invalidate()
		s.Publish(Frame{Timestamp: 101}, true)
		receive(t, late, 101)
		close(release)
		synctest.Wait()
		takeRequest(t, requests)
		time.Sleep(keyframeInterval)
		synctest.Wait()
		takeRequest(t, requests)
		if len(requests) != 0 {
			t.Fatal("more than one explicit request survived coalescing")
		}
	})
}

func TestKeyframeRetriesAndInFlightInvalidation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := newTestStream(t, Limits{MaxBytes: 10, MaxFrames: 3, MaxDuration: 100})
		started, release := make(chan struct{}), make(chan struct{})
		requests := make(chan time.Time, 2*keyframeAttempts)
		s.SetKeyframeRequester(func() {
			requests <- time.Now()
			select {
			case <-started:
			default:
				close(started)
				<-release
			}
		})
		c := subscribe(t, s, 3)
		<-started
		s.Publish(Frame{Timestamp: 1}, true)
		receive(t, c, 1)
		s.Invalidate()

		close(release)
		synctest.Wait()
		last := takeRequest(t, requests)
		for range keyframeAttempts {
			time.Sleep(keyframeInterval)
			synctest.Wait()
			now := takeRequest(t, requests)
			if now.Sub(last) != keyframeInterval {
				t.Fatal("incorrect retry spacing")
			}
			last = now
		}
		time.Sleep(2 * keyframeInterval)
		if len(requests) != 0 || s.keyframeTimer != nil {
			t.Fatal("retries did not stop after the budget")
		}
		s.Publish(Frame{Payload: make([]byte, 11)}, true)
		time.Sleep(keyframeInterval)
		synctest.Wait()
		if len(requests) != 0 {
			t.Fatal("an oversized response renewed the retry budget")
		}

		s.Invalidate()
		synctest.Wait()
		takeRequest(t, requests)
		c.Close()
		time.Sleep(2 * keyframeInterval)
		synctest.Wait()
		if len(requests) != 0 || s.keyframeTimer != nil {
			t.Fatal("closing the last waiter left a retry pending")
		}
	})
}

func takeRequest(t *testing.T, requests <-chan time.Time) time.Time {
	t.Helper()
	select {
	case now := <-requests:
		return now
	default:
		t.Fatal("expected a keyframe request")
		return time.Time{}
	}
}
