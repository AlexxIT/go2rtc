package require

import (
	"errors"
	"fmt"
	"testing"
	"time"
)

type fatalCapture struct {
	failures int
	fatal    int
}

func (c *fatalCapture) Errorf(string, ...any) { c.failures++ }

func (c *fatalCapture) Helper() {}

func (c *fatalCapture) FailNow() { c.fatal++ }

type requireTestError struct{}

func (*requireTestError) Error() string { return "require error" }

func TestRequireWrappers(t *testing.T) {
	c := &fatalCapture{}
	Equal(c, 1, 1)
	True(c, true)
	Eventually(c, func() bool { return true }, time.Second, time.Millisecond)
	if c.failures != 0 || c.fatal != 0 {
		t.Fatalf("successful assertions reported failures: %#v", c)
	}
	Equal(c, 1, 2, "message")
	if c.failures != 1 || c.fatal != 1 {
		t.Fatalf("failed assertion did not report and stop: %#v", c)
	}
}

func TestAdditionalRequireWrappers(t *testing.T) {
	c := &fatalCapture{}
	now := time.Now()
	targetErr := &requireTestError{}
	var gotErr *requireTestError

	Greater(c, 2, 1)
	NotZero(c, 1)
	ErrorAs(c, fmt.Errorf("wrapped: %w", targetErr), &gotErr)
	WithinDuration(c, now, now.Add(time.Second), time.Second)
	Regexp(c, `^foo`, "foobar")
	JSONEq(c, `{"a":1}`, ` { "a" : 1 } `)
	InDelta(c, 1, 1.1, 0.11)
	if c.failures != 0 || c.fatal != 0 || gotErr != targetErr {
		t.Fatalf("successful assertions reported failures: %#v, target error %v", c, gotErr)
	}

	Greater(c, 1, 2)
	NotZero(c, 0)
	var missing *requireTestError
	ErrorAs(c, errors.New("other"), &missing)
	WithinDuration(c, now, now.Add(2*time.Second), time.Second)
	Regexp(c, `^bar`, "foobar")
	JSONEq(c, `{"a":1}`, `{"a":2}`)
	InDelta(c, 1, 2, 0.5)
	if c.failures != 7 || c.fatal != 7 {
		t.Fatalf("failed assertions reported %d errors and %d fatal calls, want 7 each", c.failures, c.fatal)
	}
}
