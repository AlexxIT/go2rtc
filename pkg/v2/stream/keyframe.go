package stream

import "time"

// Use a single cooldown per source so multiple receivers recovering from the
// same loss cannot independently request refreshes from the producer.
const (
	keyframeInterval = time.Second
	keyframeAttempts = 3
)

// SetKeyframeRequester configures an optional producer-specific request for
// a new random access point. A nil function means requests are unsupported.
// The function runs asynchronously outside stream locks and must return
// before another request can run. An in-flight request can finish after
// the function is changed.
func (s *Stream) SetKeyframeRequester(request func()) {
	s.mu.Lock()
	s.keyframeRequester = request
	if request == nil {
		s.explicitKeyframe, s.autoKeyframes = false, 0
		s.updateKeyframeTimer()
	} else {
		s.queueKeyframeRequest(false)
	}
	s.mu.Unlock()
}

// RequestKeyframe asks the producer for a new random access point. Requests
// coalesce into one pending request, including while a callback runs.
// Dispatches are at least one second apart per source. Automatic requests
// make up to three attempts while waiting, with new demand renewing the
// budget. Delivery resumes when usable media arrives.
func (s *Stream) RequestKeyframe() {
	s.mu.Lock()
	s.queueKeyframeRequest(true)
	s.mu.Unlock()
}

func (s *Stream) queueKeyframeRequest(explicit bool) {
	if s.keyframeRequester == nil {
		return
	}

	if explicit {
		s.explicitKeyframe = true
	} else if s.needsKeyframe() {
		s.autoKeyframes = keyframeAttempts
	}
	s.updateKeyframeTimer()
}

// All timer state is guarded by mu. If Stop loses to the dispatch, that
// callback still owns the timer slot and will recheck the current demand.
func (s *Stream) updateKeyframeTimer() {
	if s.autoKeyframes != 0 && !s.needsKeyframe() {
		s.autoKeyframes = 0
	}
	if s.keyframeRequester == nil || (!s.explicitKeyframe && s.autoKeyframes == 0) {
		if s.keyframeTimer != nil && s.keyframeTimer.Stop() {
			s.keyframeTimer = nil
		}
		return
	}
	if !s.keyframeRunning && s.keyframeTimer == nil {
		s.keyframeTimer = time.AfterFunc(time.Until(s.lastKeyframe.Add(keyframeInterval)), s.fireKeyframeRequest)
	}
}

func (s *Stream) needsKeyframe() bool {
	if len(s.gop) == 0 {
		for c := range s.consumers {
			if c.waiting {
				return true
			}
		}
	}
	return false
}

func (s *Stream) fireKeyframeRequest() {
	s.mu.Lock()
	s.keyframeTimer = nil
	if s.autoKeyframes != 0 && !s.needsKeyframe() {
		s.autoKeyframes = 0
	}
	request := s.keyframeRequester
	if request == nil || (!s.explicitKeyframe && s.autoKeyframes == 0) {
		s.mu.Unlock()
		return
	}
	s.explicitKeyframe = false
	if s.autoKeyframes > 0 {
		s.autoKeyframes--
	}
	s.keyframeRunning = true
	s.lastKeyframe = time.Now()
	s.mu.Unlock()

	defer func() {
		s.mu.Lock()
		s.keyframeRunning = false
		s.updateKeyframeTimer()
		s.mu.Unlock()
	}()
	request()
}
