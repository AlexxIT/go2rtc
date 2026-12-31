package miss

import (
	"strings"
	"testing"
)

func TestParseMotorReply(t *testing.T) {
	for _, tc := range []struct {
		in   string
		a, e int
		err  string
	}{
		{in: `{"ret":0, "angle":54,"elevation":56}`, a: 54, e: 56},        // C200
		{in: `{"ret":0,"angle":84.6,"elevation":2.59}`, a: 85, e: 3},      // degrees, other models
		{in: "{\"ret\":0,\"angle\":48,\"elevation\":1}\x00", a: 48, e: 1}, // trailing NUL, C300
		{in: `{"ret":-5,"angle":1,"elevation":1}`, err: "ret -5"},
		{in: `{"ret":0}`, err: "no position"},
	} {
		a, e, err := parseMotorReply([]byte(strings.TrimRight(tc.in, "\x00")))
		if tc.err != "" {
			if err == nil || !strings.Contains(err.Error(), tc.err) {
				t.Errorf("%s: err=%v, want %q", tc.in, err, tc.err)
			}
			continue
		}
		if err != nil || a != tc.a || e != tc.e {
			t.Errorf("%s: got %d,%d,%v want %d,%d", tc.in, a, e, err, tc.a, tc.e)
		}
	}
}

// fakeMotor is a camera like the C200: a pan step is 4 units, a tilt step 13,
// both stopped short of the scale's ends.
type fakeMotor struct {
	a, e, steps int
	drop        int // steps to ignore, as a camera does mid-move
}

func (m *fakeMotor) position() (int, int, error) { return m.a, m.e, nil }

func (m *fakeMotor) step(op int) error {
	m.steps++
	if m.drop > 0 {
		m.drop--
		return nil
	}
	switch op {
	case motorLeft:
		m.a = min(m.a+4, 100)
	case motorRight:
		m.a = max(m.a-4, 2)
	case motorUp:
		m.e = min(m.e+13, 100)
	case motorDown:
		m.e = max(m.e-13, 5)
	}
	return nil
}

func near(got, want, delta int) bool { return abs(got-want) <= delta }

func TestStepTo(t *testing.T) {
	for _, tc := range []struct{ a, e, toA, toE int }{
		{50, 56, 20, 30},
		{20, 30, 50, 56},
		{50, 56, 50, 56}, // already there
	} {
		m := &fakeMotor{a: tc.a, e: tc.e}
		if err := stepTo(tc.toA, tc.toE, m.position, m.step); err != nil {
			t.Fatal(err)
		}
		// within half a step: 4 for pan, 13 for tilt
		if !near(m.a, tc.toA, 2) || !near(m.e, tc.toE, 6) {
			t.Errorf("%d,%d -> %d,%d: ended at %d,%d", tc.a, tc.e, tc.toA, tc.toE, m.a, m.e)
		}
	}
}

func TestStepToEndStops(t *testing.T) {
	m := &fakeMotor{a: 50, e: 56}
	if err := stepTo(101, 101, m.position, m.step); err != nil {
		t.Fatal(err)
	}
	// pan stops at its end stop; tilt within half a step of 101
	if m.a != 100 || !near(m.e, 101, 6) || m.steps > 25 {
		t.Errorf("ended at %d,%d after %d steps", m.a, m.e, m.steps)
	}
}

func TestStepToDroppedStep(t *testing.T) {
	m := &fakeMotor{a: 50, e: 56, drop: 2}
	if err := stepTo(30, 56, m.position, m.step); err != nil {
		t.Fatal(err)
	}
	if !near(m.a, 30, 2) {
		t.Errorf("two dropped steps were taken for an end stop: ended at %d", m.a)
	}
}
