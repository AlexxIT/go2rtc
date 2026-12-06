package main

import (
	"fmt"
	"runtime/debug"
)

type testCase struct {
	name string
	run  func(*scenario)
}

// A scenario is executed on a single goroutine. A failed assertion aborts it,
// but deferred functions and all registered cleanup functions still run.
type scenario struct {
	name     string
	failed   bool
	errors   []error
	cleanups []func()
}

type assertionFailure struct{ err error }

func (s *scenario) fail(v any) { s.failf("%v", v) }
func (s *scenario) failf(format string, args ...any) {
	panic(assertionFailure{fmt.Errorf(format, args...)})
}
func (s *scenario) cleanup(fn func()) { s.cleanups = append(s.cleanups, fn) }

func (s *scenario) execute(fn func()) {
	defer func() {
		if p := recover(); p != nil {
			s.failed = true
			if failure, ok := p.(assertionFailure); ok {
				s.errors = append(s.errors, failure.err)
			} else {
				s.errors = append(s.errors, fmt.Errorf("panic: %v\n%s", p, debug.Stack()))
			}
		}
	}()
	fn()
}

func runCase(tc testCase) []error {
	s := &scenario{name: tc.name}
	s.execute(func() { tc.run(s) })
	for len(s.cleanups) > 0 {
		i := len(s.cleanups) - 1
		fn := s.cleanups[i]
		s.cleanups = s.cleanups[:i]
		s.execute(fn)
	}
	return s.errors
}
