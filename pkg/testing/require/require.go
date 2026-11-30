package require

import (
	"time"

	"github.com/AlexxIT/go2rtc/pkg/testing/assert"
)

// TestingT is the minimal testing interface needed by the required assertions.
type TestingT interface {
	assert.TestingT
	FailNow()
}

func check(t TestingT, ok bool) {
	if !ok {
		t.FailNow()
	}
}

// Equal fails the test if expected and actual differ.
func Equal(t TestingT, expected, actual any, msgAndArgs ...any) {
	t.Helper()
	check(t, assert.Equal(t, expected, actual, msgAndArgs...))
}

// NotEqual fails the test if expected and actual are equal.
func NotEqual(t TestingT, expected, actual any, msgAndArgs ...any) {
	t.Helper()
	check(t, assert.NotEqual(t, expected, actual, msgAndArgs...))
}

// EqualValues fails the test if expected and actual differ after conversion.
func EqualValues(t TestingT, expected, actual any, msgAndArgs ...any) {
	t.Helper()
	check(t, assert.EqualValues(t, expected, actual, msgAndArgs...))
}

// NotEqualValues fails the test if expected and actual are equal after conversion.
func NotEqualValues(t TestingT, expected, actual any, msgAndArgs ...any) {
	t.Helper()
	check(t, assert.NotEqualValues(t, expected, actual, msgAndArgs...))
}

// True fails the test if value is false.
func True(t TestingT, value bool, msgAndArgs ...any) {
	t.Helper()
	check(t, assert.True(t, value, msgAndArgs...))
}

// False fails the test if value is true.
func False(t TestingT, value bool, msgAndArgs ...any) {
	t.Helper()
	check(t, assert.False(t, value, msgAndArgs...))
}

// Nil fails the test if object is not nil.
func Nil(t TestingT, object any, msgAndArgs ...any) {
	t.Helper()
	check(t, assert.Nil(t, object, msgAndArgs...))
}

// NotNil fails the test if object is nil.
func NotNil(t TestingT, object any, msgAndArgs ...any) {
	t.Helper()
	check(t, assert.NotNil(t, object, msgAndArgs...))
}

// Empty fails the test if object is not empty.
func Empty(t TestingT, object any, msgAndArgs ...any) {
	t.Helper()
	check(t, assert.Empty(t, object, msgAndArgs...))
}

// NotEmpty fails the test if object is empty.
func NotEmpty(t TestingT, object any, msgAndArgs ...any) {
	t.Helper()
	check(t, assert.NotEmpty(t, object, msgAndArgs...))
}

// NotZero fails the test if object is its type's zero value.
func NotZero(t TestingT, object any, msgAndArgs ...any) {
	t.Helper()
	check(t, assert.NotZero(t, object, msgAndArgs...))
}

// Zero fails the test if i is not its type's zero value.
func Zero(t TestingT, i any, msgAndArgs ...any) {
	t.Helper()
	check(t, assert.Zero(t, i, msgAndArgs...))
}

// Len fails the test if object does not have the requested length.
func Len(t TestingT, object any, length int, msgAndArgs ...any) {
	t.Helper()
	check(t, assert.Len(t, object, length, msgAndArgs...))
}

// Contains fails the test if s does not contain contains.
func Contains(t TestingT, s, contains any, msgAndArgs ...any) {
	t.Helper()
	check(t, assert.Contains(t, s, contains, msgAndArgs...))
}

// NotContains fails the test if s contains contains.
func NotContains(t TestingT, s, contains any, msgAndArgs ...any) {
	t.Helper()
	check(t, assert.NotContains(t, s, contains, msgAndArgs...))
}

// Error fails the test if err is nil.
func Error(t TestingT, err error, msgAndArgs ...any) {
	t.Helper()
	check(t, assert.Error(t, err, msgAndArgs...))
}

// NoError fails the test if err is non-nil.
func NoError(t TestingT, err error, msgAndArgs ...any) {
	t.Helper()
	check(t, assert.NoError(t, err, msgAndArgs...))
}

// ErrorIs fails the test if err and its wrapped errors do not match target.
func ErrorIs(t TestingT, err, target error, msgAndArgs ...any) {
	t.Helper()
	check(t, assert.ErrorIs(t, err, target, msgAndArgs...))
}

// ErrorAs fails the test if err or one of its wrapped errors does not match target.
func ErrorAs(t TestingT, err error, target any, msgAndArgs ...any) {
	t.Helper()
	check(t, assert.ErrorAs(t, err, target, msgAndArgs...))
}

// ErrorContains fails the test if the error text does not contain the requested text.
func ErrorContains(t TestingT, theError error, contains string, msgAndArgs ...any) {
	t.Helper()
	check(t, assert.ErrorContains(t, theError, contains, msgAndArgs...))
}

// EqualError fails the test if the error text does not equal errString.
func EqualError(t TestingT, theError error, errString string, msgAndArgs ...any) {
	t.Helper()
	check(t, assert.EqualError(t, theError, errString, msgAndArgs...))
}

// Same fails the test if expected and actual are not the same pointer.
func Same(t TestingT, expected, actual any, msgAndArgs ...any) {
	t.Helper()
	check(t, assert.Same(t, expected, actual, msgAndArgs...))
}

// NotSame fails the test if expected and actual are the same pointer.
func NotSame(t TestingT, expected, actual any, msgAndArgs ...any) {
	t.Helper()
	check(t, assert.NotSame(t, expected, actual, msgAndArgs...))
}

// Positive fails the test if e is not greater than zero.
func Positive(t TestingT, e any, msgAndArgs ...any) {
	t.Helper()
	check(t, assert.Positive(t, e, msgAndArgs...))
}

// Less fails the test if e1 is not less than e2.
func Less(t TestingT, e1, e2 any, msgAndArgs ...any) {
	t.Helper()
	check(t, assert.Less(t, e1, e2, msgAndArgs...))
}

// LessOrEqual fails the test if e1 is greater than e2.
func LessOrEqual(t TestingT, e1, e2 any, msgAndArgs ...any) {
	t.Helper()
	check(t, assert.LessOrEqual(t, e1, e2, msgAndArgs...))
}

// GreaterOrEqual fails the test if e1 is less than e2.
func GreaterOrEqual(t TestingT, e1, e2 any, msgAndArgs ...any) {
	t.Helper()
	check(t, assert.GreaterOrEqual(t, e1, e2, msgAndArgs...))
}

// Greater fails the test if e1 is not greater than e2.
func Greater(t TestingT, e1, e2 any, msgAndArgs ...any) {
	t.Helper()
	check(t, assert.Greater(t, e1, e2, msgAndArgs...))
}

// WithinDuration fails the test if expected and actual differ by more than delta.
func WithinDuration(t TestingT, expected, actual time.Time, delta time.Duration, msgAndArgs ...any) {
	t.Helper()
	check(t, assert.WithinDuration(t, expected, actual, delta, msgAndArgs...))
}

// Regexp fails the test if rx does not match str.
func Regexp(t TestingT, rx, str any, msgAndArgs ...any) {
	t.Helper()
	check(t, assert.Regexp(t, rx, str, msgAndArgs...))
}

// JSONEq fails the test if expected and actual are not equivalent JSON values.
func JSONEq(t TestingT, expected, actual string, msgAndArgs ...any) {
	t.Helper()
	check(t, assert.JSONEq(t, expected, actual, msgAndArgs...))
}

// InDelta fails the test if expected and actual differ by more than delta.
func InDelta(t TestingT, expected, actual any, delta float64, msgAndArgs ...any) {
	t.Helper()
	check(t, assert.InDelta(t, expected, actual, delta, msgAndArgs...))
}

// NotPanics fails the test if f panics.
func NotPanics(t TestingT, f func(), msgAndArgs ...any) {
	t.Helper()
	check(t, assert.NotPanics(t, f, msgAndArgs...))
}

// Eventually fails the test if condition stays false until waitFor expires.
func Eventually(t TestingT, condition func() bool, waitFor, tick time.Duration, msgAndArgs ...any) {
	t.Helper()
	check(t, assert.Eventually(t, condition, waitFor, tick, msgAndArgs...))
}
