package assert_test

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/AlexxIT/go2rtc/pkg/testing/assert"
	"github.com/AlexxIT/go2rtc/pkg/testing/require"
)

func TestFailureSourceLocations(t *testing.T) {
	const childEnv = "GO2RTC_ASSERT_LOCATION_CHILD"
	if os.Getenv(childEnv) == "1" {
		_, file, line, _ := runtime.Caller(0)
		fmt.Printf("EXPECTED_ASSERT=%s:%d\n", filepath.Base(file), line+2)
		assert.Equal(t, 1, 2)
		_, file, line, _ = runtime.Caller(0)
		fmt.Printf("EXPECTED_REQUIRE=%s:%d\n", filepath.Base(file), line+2)
		require.Equal(t, 1, 2)
		return
	}

	cmd := exec.Command(os.Args[0], "-test.run=^TestFailureSourceLocations$")
	cmd.Env = append(os.Environ(), childEnv+"=1")
	output, err := cmd.CombinedOutput()
	if err == nil {
		t.Fatalf("child test unexpectedly passed:\n%s", output)
	}

	for _, marker := range []string{"EXPECTED_ASSERT=", "EXPECTED_REQUIRE="} {
		location, ok := markerValue(string(output), marker)
		if !ok {
			t.Fatalf("child output lacks %s marker:\n%s", marker, output)
		}
		if !strings.Contains(string(output), location+": Not equal") {
			t.Errorf("failure was not reported at %s:\n%s", location, output)
		}
	}
}

func markerValue(output, marker string) (string, bool) {
	for _, line := range strings.Split(output, "\n") {
		if i := strings.Index(line, marker); i >= 0 {
			return strings.TrimSpace(line[i+len(marker):]), true
		}
	}
	return "", false
}
