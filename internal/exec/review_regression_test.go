package exec

import (
	"fmt"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/AlexxIT/go2rtc/pkg/core"
)

// An early exit must be reported even if writing the WAV header fails before Start.
func TestBackchannelHeaderExitDiagnostics(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	command := fmt.Sprintf(`"%s" -test.run=^TestBackchannelHelperProcess$ -- exit-error`, exe)
	prod, err := openTestBackchannel("exec:test", command, url.Values{
		"format": {"wav"}, "audio": {"s16le/16000/1"},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = prod.Stop() })
	p := prod.(*duplexProducer)

	// Done also guarantees that the process's stderr has been collected.
	select {
	case <-p.process.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("child did not exit")
	}

	media := p.GetMedias()[0]
	codec := media.Codecs[0]
	track := core.NewReceiver(media, codec)
	err = p.AddTrack(media, codec, track)
	if err == nil || !strings.Contains(err.Error(), "backchannel test failure") {
		t.Fatalf("AddTrack error = %v, want child stderr", err)
	}
}

// Backchannel errors should identify the failing transport, not stdout.
func TestBackchannelErrorTransport(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	command := fmt.Sprintf(`"%s" -test.run=^TestBackchannelHelperProcess$ -- exit-error`, exe)
	prod, err := openTestBackchannel("exec:test", command, url.Values{"format": {"pcm"}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = prod.Stop() })

	done := make(chan error, 1)
	go func() { done <- prod.Start() }()
	err = waitTestBackchannelResult(t, done)
	if err == nil || !strings.Contains(err.Error(), "exec/backchannel:") {
		t.Fatalf("Start error = %v, want exec/backchannel prefix", err)
	}
}
