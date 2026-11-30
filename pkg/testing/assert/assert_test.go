package assert

import (
	"errors"
	"fmt"
	"io"
	"math"
	"regexp"
	"strings"
	"testing"
	"time"
)

type capture struct {
	failures []string
}

type assertionTestError struct{}

func (*assertionTestError) Error() string { return "assertion error" }

func (c *capture) Errorf(format string, args ...any) {
	c.failures = append(c.failures, fmt.Sprintf(format, args...))
}

func (c *capture) Helper() {}

func TestAssertions(t *testing.T) {
	type testCase struct {
		name       string
		assert     func(*capture) bool
		want       bool
		wantErrors int
	}

	wrappedErr := fmt.Errorf("wrapped: %w", io.EOF)
	p := new(int)
	tests := []testCase{
		{"Equal pass", func(c *capture) bool { return Equal(c, []byte{1}, []byte{1}) }, true, 0},
		{"Equal type mismatch", func(c *capture) bool { return Equal(c, 1, int64(1)) }, false, 1},
		{"Equal rejects functions", func(c *capture) bool { return Equal(c, func() {}, func() {}) }, false, 1},
		{"NotEqual pass", func(c *capture) bool { return NotEqual(c, 1, 2) }, true, 0},
		{"NotEqual fail", func(c *capture) bool { return NotEqual(c, 1, 1) }, false, 1},
		{"NotEqual rejects functions", func(c *capture) bool { return NotEqual(c, func() {}, func() {}) }, false, 1},
		{"EqualValues pass", func(c *capture) bool { return EqualValues(c, int8(1), int64(1)) }, true, 0},
		{"EqualValues fail", func(c *capture) bool { return EqualValues(c, 1, 2) }, false, 1},
		{"EqualValues signed width conversion", func(c *capture) bool { return EqualValues(c, int8(1), int64(1)) }, true, 0},
		{"EqualValues rejects signed overflow", func(c *capture) bool { return EqualValues(c, uint64(math.MaxUint64), int64(-1)) }, false, 1},
		{"EqualValues rejects lossy float conversion", func(c *capture) bool { return EqualValues(c, float32(1.1), float64(1.1)) }, false, 1},
		{"EqualValues exact float conversion", func(c *capture) bool { return EqualValues(c, float32(1), float64(1)) }, true, 0},
		{"EqualValues rejects NaN", func(c *capture) bool { return EqualValues(c, math.NaN(), math.NaN()) }, false, 1},
		{"NotEqualValues pass", func(c *capture) bool { return NotEqualValues(c, 1, 2) }, true, 0},
		{"NotEqualValues fail", func(c *capture) bool { return NotEqualValues(c, int8(1), int64(1)) }, false, 1},
		{"True pass", func(c *capture) bool { return True(c, true) }, true, 0},
		{"True fail", func(c *capture) bool { return True(c, false) }, false, 1},
		{"False pass", func(c *capture) bool { return False(c, false) }, true, 0},
		{"False fail", func(c *capture) bool { return False(c, true) }, false, 1},
		{"Nil typed pointer", func(c *capture) bool { return Nil(c, (*int)(nil)) }, true, 0},
		{"Nil fail", func(c *capture) bool { return Nil(c, 1) }, false, 1},
		{"NotNil pass", func(c *capture) bool { return NotNil(c, 1) }, true, 0},
		{"NotNil fail", func(c *capture) bool { return NotNil(c, nil) }, false, 1},
		{"Empty zero array", func(c *capture) bool { return Empty(c, [2]int{}) }, true, 0},
		{"Empty pointer", func(c *capture) bool { return Empty(c, new([0]int)) }, true, 0},
		{"Empty fail", func(c *capture) bool { return Empty(c, []int{1}) }, false, 1},
		{"NotEmpty pass", func(c *capture) bool { return NotEmpty(c, []int{1}) }, true, 0},
		{"NotEmpty fail", func(c *capture) bool { return NotEmpty(c, nil) }, false, 1},
		{"Zero pass", func(c *capture) bool { return Zero(c, time.Duration(0)) }, true, 0},
		{"Zero fail", func(c *capture) bool { return Zero(c, 1) }, false, 1},
		{"Len slice", func(c *capture) bool { return Len(c, []int{1, 2}, 2) }, true, 0},
		{"Len invalid value", func(c *capture) bool { return Len(c, 1, 0) }, false, 1},
		{"Contains string", func(c *capture) bool { return Contains(c, "hello", "ell") }, true, 0},
		{"Contains slice", func(c *capture) bool { return Contains(c, []any{1, "x"}, "x") }, true, 0},
		{"Contains map key", func(c *capture) bool { return Contains(c, map[string]int{"k": 1}, "k") }, true, 0},
		{"Contains fail", func(c *capture) bool { return Contains(c, []int{1}, 2) }, false, 1},
		{"NotContains pass", func(c *capture) bool { return NotContains(c, []int{1}, 2) }, true, 0},
		{"NotContains invalid container", func(c *capture) bool { return NotContains(c, 1, 2) }, false, 1},
		{"NotContains fail", func(c *capture) bool { return NotContains(c, []int{1}, 1) }, false, 1},
		{"Error pass", func(c *capture) bool { return Error(c, errors.New("err")) }, true, 0},
		{"Error fail", func(c *capture) bool { return Error(c, nil) }, false, 1},
		{"NoError pass", func(c *capture) bool { return NoError(c, nil) }, true, 0},
		{"NoError fail", func(c *capture) bool { return NoError(c, errors.New("err")) }, false, 1},
		{"ErrorIs wrapped", func(c *capture) bool { return ErrorIs(c, wrappedErr, io.EOF) }, true, 0},
		{"ErrorIs fail", func(c *capture) bool { return ErrorIs(c, wrappedErr, errors.New("other")) }, false, 1},
		{"ErrorContains pass", func(c *capture) bool { return ErrorContains(c, wrappedErr, "wrapped") }, true, 0},
		{"ErrorContains fail", func(c *capture) bool { return ErrorContains(c, wrappedErr, "missing") }, false, 1},
		{"EqualError pass", func(c *capture) bool { return EqualError(c, errors.New("err"), "err") }, true, 0},
		{"EqualError fail", func(c *capture) bool { return EqualError(c, errors.New("err"), "other") }, false, 1},
		{"Same pass", func(c *capture) bool { return Same(c, p, p) }, true, 0},
		{"Same different pointers", func(c *capture) bool { return Same(c, p, new(int)) }, false, 1},
		{"NotSame pass", func(c *capture) bool { return NotSame(c, p, new(int)) }, true, 0},
		{"NotSame fail", func(c *capture) bool { return NotSame(c, p, p) }, false, 1},
		{"NotSame invalid arguments", func(c *capture) bool { return NotSame(c, 1, 2) }, false, 1},
		{"Positive pass", func(c *capture) bool { return Positive(c, 1) }, true, 0},
		{"Positive fail", func(c *capture) bool { return Positive(c, 0) }, false, 1},
		{"Less pass", func(c *capture) bool { return Less(c, 1, 2) }, true, 0},
		{"Less fail", func(c *capture) bool { return Less(c, 2, 1) }, false, 1},
		{"LessOrEqual pass", func(c *capture) bool { return LessOrEqual(c, 1, 1) }, true, 0},
		{"LessOrEqual fail", func(c *capture) bool { return LessOrEqual(c, 2, 1) }, false, 1},
		{"GreaterOrEqual pass", func(c *capture) bool { return GreaterOrEqual(c, 2, 2) }, true, 0},
		{"GreaterOrEqual fail", func(c *capture) bool { return GreaterOrEqual(c, 1, 2) }, false, 1},
		{"NotPanics pass", func(c *capture) bool { return NotPanics(c, func() {}) }, true, 0},
		{"NotPanics fail", func(c *capture) bool { return NotPanics(c, func() { panic("boom") }) }, false, 1},
		{"Eventually pass", func(c *capture) bool {
			return Eventually(c, func() bool { return true }, time.Second, time.Millisecond)
		}, true, 0},
		{"Eventually timeout", func(c *capture) bool {
			return Eventually(c, func() bool { return false }, 5*time.Millisecond, time.Millisecond)
		}, false, 1},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			c := &capture{}
			if got := test.assert(c); got != test.want {
				t.Errorf("got %v, want %v", got, test.want)
			}
			if got := len(c.failures); got != test.wantErrors {
				t.Errorf("recorded %d Errorf calls, want %d: %v", got, test.wantErrors, c.failures)
			}
		})
	}
}

func TestComparisonEdgeCases(t *testing.T) {
	c := &capture{}
	if !Less(c, "a", "b") {
		t.Fatal("supported comparisons failed")
	}
	if Less(c, int(1), int64(2)) || Less(c, math.NaN(), math.NaN()) || Positive(c, math.NaN()) || Positive(c, "x") {
		t.Fatal("invalid comparisons passed")
	}
	if !Positive(c, time.Duration(1)) {
		t.Fatal("named numeric type comparison failed")
	}
}

func TestAdditionalAssertions(t *testing.T) {
	targetErr := &assertionTestError{}
	wrappedErr := fmt.Errorf("wrapped: %w", targetErr)
	now := time.Now()
	tests := []struct {
		name       string
		assert     func(*capture) bool
		want       bool
		wantErrors int
	}{
		{"Greater pass", func(c *capture) bool { return Greater(c, 2, 1) }, true, 0},
		{"Greater fail", func(c *capture) bool { return Greater(c, 1, 2) }, false, 1},
		{"Greater invalid types", func(c *capture) bool { return Greater(c, 1, "2") }, false, 1},
		{"NotZero pass", func(c *capture) bool { return NotZero(c, 1) }, true, 0},
		{"NotZero fail", func(c *capture) bool { return NotZero(c, 0) }, false, 1},
		{"NotZero nil", func(c *capture) bool { return NotZero(c, nil) }, false, 1},
		{"NotZero typed nil", func(c *capture) bool { return NotZero(c, (*int)(nil)) }, false, 1},
		{"ErrorAs wrapped", func(c *capture) bool {
			var got *assertionTestError
			return ErrorAs(c, wrappedErr, &got) && got == targetErr
		}, true, 0},
		{"ErrorAs fail", func(c *capture) bool {
			var got *assertionTestError
			return ErrorAs(c, io.EOF, &got)
		}, false, 1},
		{"WithinDuration pass", func(c *capture) bool {
			return WithinDuration(c, now, now.Add(time.Second), time.Second)
		}, true, 0},
		{"WithinDuration fail", func(c *capture) bool {
			return WithinDuration(c, now, now.Add(2*time.Second), time.Second)
		}, false, 1},
		{"WithinDuration negative delta", func(c *capture) bool {
			return WithinDuration(c, now, now, -time.Second)
		}, false, 1},
		{"Regexp string pattern", func(c *capture) bool { return Regexp(c, `^foo`, "foobar") }, true, 0},
		{"Regexp compiled pattern", func(c *capture) bool {
			return Regexp(c, regexp.MustCompile(`bar$`), "foobar")
		}, true, 0},
		{"Regexp bytes", func(c *capture) bool { return Regexp(c, `foo`, []byte("foobar")) }, true, 0},
		{"Regexp mismatch", func(c *capture) bool { return Regexp(c, `^bar`, "foobar") }, false, 1},
		{"Regexp invalid pattern", func(c *capture) bool { return Regexp(c, `(`, "foobar") }, false, 1},
		{"Regexp nil compiled pattern", func(c *capture) bool { return Regexp(c, (*regexp.Regexp)(nil), "foobar") }, false, 1},
		{"JSONEq reordered keys", func(c *capture) bool {
			return JSONEq(c, `{"a":1,"b":[true,null]}`, `{"b":[true,null],"a":1}`)
		}, true, 0},
		{"JSONEq mismatch", func(c *capture) bool { return JSONEq(c, `{"a":1}`, `{"a":2}`) }, false, 1},
		{"JSONEq invalid expected", func(c *capture) bool { return JSONEq(c, `{`, `{}`) }, false, 1},
		{"JSONEq invalid actual", func(c *capture) bool { return JSONEq(c, `{}`, `{`) }, false, 1},
		{"InDelta pass", func(c *capture) bool { return InDelta(c, 1, 1.09, 0.1) }, true, 0},
		{"InDelta boundary", func(c *capture) bool { return InDelta(c, 1.0, 1.5, 0.5) }, true, 0},
		{"InDelta fail", func(c *capture) bool { return InDelta(c, 1, 2, 0.5) }, false, 1},
		{"InDelta invalid type", func(c *capture) bool { return InDelta(c, "1", 1, 0.5) }, false, 1},
		{"InDelta NaN", func(c *capture) bool { return InDelta(c, math.NaN(), math.NaN(), 1) }, false, 1},
		{"InDelta NaN delta", func(c *capture) bool { return InDelta(c, 1, 1, math.NaN()) }, false, 1},
		{"InDelta negative delta", func(c *capture) bool { return InDelta(c, 1, 1, -1) }, false, 1},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			c := &capture{}
			if got := test.assert(c); got != test.want {
				t.Errorf("got %v, want %v", got, test.want)
			}
			if got := len(c.failures); got != test.wantErrors {
				t.Errorf("recorded %d Errorf calls, want %d: %v", got, test.wantErrors, c.failures)
			}
		})
	}
}

func TestFailureMessage(t *testing.T) {
	c := &capture{}
	if Equal(c, 1, 2, "got %d", 3) || len(c.failures) != 1 || !strings.Contains(c.failures[0], "got 3") {
		t.Fatalf("unexpected failure message: %#v", c.failures)
	}
}

func TestJSONEqFailureMessage(t *testing.T) {
	const expected = `{"value":1}`
	const actual = `{"value":2}`
	c := &capture{}
	if JSONEq(c, expected, actual) || len(c.failures) != 1 {
		t.Fatalf("unexpected JSONEq result: %#v", c.failures)
	}
	if !strings.Contains(c.failures[0], expected) || !strings.Contains(c.failures[0], actual) {
		t.Fatalf("failure message does not include both JSON values: %q", c.failures[0])
	}
}

func TestEventuallyReturnsBeforeConditionCompletes(t *testing.T) {
	c := &capture{}
	started := make(chan struct{})
	release := make(chan struct{})
	finished := make(chan struct{})
	result := make(chan bool, 1)
	go func() {
		result <- Eventually(c, func() bool {
			close(started)
			<-release
			close(finished)
			return false
		}, 20*time.Millisecond, time.Millisecond)
	}()
	<-started

	var got bool
	select {
	case got = <-result:
	case <-time.After(time.Second):
		close(release)
		<-finished
		t.Fatal("Eventually blocked until its condition completed")
	}
	select {
	case <-finished:
		t.Fatal("condition completed before Eventually returned")
	default:
	}
	close(release)
	<-finished
	if got || len(c.failures) != 1 {
		t.Fatalf("got %v with %d failures, want false with one failure", got, len(c.failures))
	}
}
