package roborock

import (
	"testing"
	"time"
)

func TestCandidateGateFollowsSDPResult(t *testing.T) {
	for _, sent := range []bool{false, true} {
		ready := make(chan struct{})
		started := make(chan struct{})
		result := make(chan bool, 1)
		go func() {
			close(started)
			result <- candidateAfterSDP(ready, &sent)
		}()
		<-started

		select {
		case <-result:
			t.Fatal("candidate passed before SDP completed")
		case <-time.After(10 * time.Millisecond):
		}

		close(ready)
		if got := <-result; got != sent {
			t.Fatalf("candidate gate = %t, want SDP result %t", got, sent)
		}
	}
}
