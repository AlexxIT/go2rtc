package exec

import (
	"net/url"
	"os"
	"syscall"
	"testing"
	"time"

	"github.com/AlexxIT/go2rtc/pkg/core"
)

func TestProcessOptions(t *testing.T) {
	for _, test := range []struct {
		query string
		sig   os.Signal
		grace time.Duration
	}{
		{"", os.Kill, 5 * time.Second},
		{"killsignal=0&killtimeout=0", os.Kill, 5 * time.Second},
		{"killsignal=-1", os.Kill, 5 * time.Second},
		{"killsignal=invalid&killtimeout=invalid", os.Kill, 5 * time.Second},
		{"killsignal=15", syscall.Signal(15), 5 * time.Second},
		{"killsignal=15&killtimeout=2", syscall.Signal(15), 2 * time.Second},
		{"killsignal=15&killtimeout=-1", syscall.Signal(15), -time.Second},
		{"killtimeout=250ms", os.Kill, 250 * time.Millisecond},
		{"killtimeout=0s", os.Kill, 5 * time.Second},
		{"killtimeout=-250ms", os.Kill, -250 * time.Millisecond},
	} {
		t.Run(test.query, func(t *testing.T) {
			query, err := url.ParseQuery(test.query)
			if err != nil {
				t.Fatal(err)
			}
			opt := processOptions(query)
			if opt.KillSignal != test.sig || opt.KillTimeout != test.grace {
				t.Fatalf("got signal %v, timeout %v; want %v, %v", opt.KillSignal, opt.KillTimeout, test.sig, test.grace)
			}
		})
	}
}

func TestIOTimeout(t *testing.T) {
	for _, test := range []struct {
		value string
		want  time.Duration
	}{
		{"", core.ConnDeadline},
		{"0", core.ConnDeadline},
		{"0s", core.ConnDeadline},
		{"invalid", core.ConnDeadline},
		{"2", 2 * time.Second},
		{"250ms", 250 * time.Millisecond},
		{"-1", -time.Second},
	} {
		t.Run(test.value, func(t *testing.T) {
			if got := ioTimeout(url.Values{"timeout": {test.value}}); got != test.want {
				t.Fatalf("timeout = %v, want %v", got, test.want)
			}
		})
	}
}
