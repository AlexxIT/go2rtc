package exec

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strings"
	"testing"
)

func TestTailBuffer(t *testing.T) {
	var b tailBuffer
	var want string
	for i := 0; i < 100; i++ {
		s := strings.Repeat(fmt.Sprint(i), i*3)
		_, _ = b.Write([]byte(s))
		want += s
		if len(want) > stderrSize {
			want = want[len(want)-stderrSize:]
		}
		if b.String() != want {
			t.Fatal("wrong stderr tail")
		}
	}
}

func TestStderrWriter(t *testing.T) {
	var output bytes.Buffer
	p := startHelper(t, "exit", Options{Stderr: &output})
	var exit *exec.ExitError
	if err := wait(t, p); !errors.As(err, &exit) || exit.ExitCode() != 7 {
		t.Fatalf("Wait: %v", err)
	}
	want := strings.Repeat("x", 64<<10) + "last error"
	if output.String() != want || p.Stderr() != want[len(want)-stderrSize:] {
		t.Fatal("stderr was not captured and forwarded")
	}
}

type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) { return 0, io.ErrClosedPipe }

func TestStderrWriterError(t *testing.T) {
	p := startHelper(t, "exit", Options{Stderr: failingWriter{}})
	var exit *exec.ExitError
	if err := wait(t, p); !errors.As(err, &exit) || exit.ExitCode() != 7 {
		t.Fatalf("Wait: %v", err)
	}
	if !strings.HasSuffix(p.Stderr(), "last error") {
		t.Fatal("logging failure interrupted stderr capture")
	}
}
