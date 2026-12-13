package setup

import (
	"fmt"
	"strconv"
	"strings"
	"testing"
)

func TestFormatAlphaNum(t *testing.T) {
	value := int64(999)
	n := 5
	s1 := strings.ToUpper(fmt.Sprintf("%0"+strconv.Itoa(n)+"s", strconv.FormatInt(value, 36)))
	s2 := FormatInt36(value, n)
	if want, got := s1, s2; got != want {
		t.Fatalf("s2 = %q, want %q", got, want)
	}
}
