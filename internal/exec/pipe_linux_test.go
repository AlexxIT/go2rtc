package exec

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
)

func TestPipeProbeReapsProcess(t *testing.T) {
	pidFile := filepath.Join(t.TempDir(), "pid")

	// Keep the process alive after producing an unsupported header.
	// The probe must stop and reap it before returning an error.
	command := fmt.Sprintf(`sh -c 'echo $$ > "$1"; head -c 4096 /dev/zero; exec sleep 60' sh "%s"`, pidFile)
	prod, err := Open("exec:test", command, nil, nil)
	if prod != nil {
		t.Fatalf("producer = %v, want nil", prod)
	}
	if err == nil || !strings.Contains(err.Error(), "exec/pipe:") {
		t.Fatalf("error = %v, want substring %q", err, "exec/pipe:")
	}

	b, err := os.ReadFile(pidFile)
	if err != nil {
		t.Fatal(err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(b)))
	if err != nil {
		t.Fatal(err)
	}
	if err = syscall.Kill(pid, 0); !errors.Is(err, syscall.ESRCH) {
		t.Fatalf("process %d was not reaped: %v", pid, err)
	}
}
