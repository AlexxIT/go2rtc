package assert

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"reflect"
	"regexp"
	"runtime/debug"
	"strings"
	"time"
)

// TestingT is the minimal testing interface used by the assertions.
type TestingT interface {
	Helper()
	Errorf(format string, args ...any)
}

func fail(t TestingT, msg string, args ...any) bool {
	t.Helper()
	if len(args) > 0 {
		if format, ok := args[0].(string); ok && len(args) > 1 {
			msg += ": " + fmt.Sprintf(format, args[1:]...)
		} else {
			msg += ": " + fmt.Sprint(args...)
		}
	}
	t.Errorf("%s", msg)
	return false
}

func isFunction(value any) bool {
	return value != nil && reflect.TypeOf(value).Kind() == reflect.Func
}

func equalValues(a, b any) bool {
	if reflect.DeepEqual(a, b) {
		return true
	}

	x, y := reflect.ValueOf(a), reflect.ValueOf(b)
	if !x.IsValid() || !y.IsValid() {
		return false
	}

	switch {
	case isSigned(x.Kind()) && isSigned(y.Kind()):
		return x.Int() == y.Int()
	case isUnsigned(x.Kind()) && isUnsigned(y.Kind()):
		return x.Uint() == y.Uint()
	case isSigned(x.Kind()) && isUnsigned(y.Kind()):
		return x.Int() >= 0 && uint64(x.Int()) == y.Uint()
	case isUnsigned(x.Kind()) && isSigned(y.Kind()):
		return y.Int() >= 0 && x.Uint() == uint64(y.Int())
	case isFloat(x.Kind()) && isFloat(y.Kind()):
		return x.Float() == y.Float()
	default:
		return false
	}
}

func isSigned(k reflect.Kind) bool {
	return k >= reflect.Int && k <= reflect.Int64
}

func isUnsigned(k reflect.Kind) bool {
	return k >= reflect.Uint && k <= reflect.Uintptr
}

func isFloat(k reflect.Kind) bool {
	return k == reflect.Float32 || k == reflect.Float64
}

// Equal reports whether expected and actual have equal values.
func Equal(t TestingT, expected, actual any, msgAndArgs ...any) bool {
	t.Helper()
	if isFunction(expected) || isFunction(actual) {
		return fail(t, "Invalid operation: function arguments cannot be compared", msgAndArgs...)
	}
	if reflect.DeepEqual(expected, actual) {
		return true
	}
	return fail(t, fmt.Sprintf("Not equal: expected (%T) %#v, actual (%T) %#v", expected, expected, actual, actual), msgAndArgs...)
}

// NotEqual reports whether expected and actual have different values.
func NotEqual(t TestingT, expected, actual any, msgAndArgs ...any) bool {
	t.Helper()
	if isFunction(expected) || isFunction(actual) {
		return fail(t, "Invalid operation: function arguments cannot be compared", msgAndArgs...)
	}
	if !reflect.DeepEqual(expected, actual) {
		return true
	}
	return fail(t, fmt.Sprintf("Should not be equal: (%T) %#v", actual, actual), msgAndArgs...)
}

// EqualValues reports whether expected and actual are equal after conversion.
func EqualValues(t TestingT, expected, actual any, msgAndArgs ...any) bool {
	t.Helper()
	if equalValues(expected, actual) {
		return true
	}
	return fail(t, fmt.Sprintf("Not equal values: expected (%T) %#v, actual (%T) %#v", expected, expected, actual, actual), msgAndArgs...)
}

// NotEqualValues reports whether expected and actual differ after conversion.
func NotEqualValues(t TestingT, expected, actual any, msgAndArgs ...any) bool {
	t.Helper()
	if !equalValues(expected, actual) {
		return true
	}
	return fail(t, fmt.Sprintf("Should not be equal values: (%T) %#v", actual, actual), msgAndArgs...)
}

// True reports whether value is true.
func True(t TestingT, value bool, msgAndArgs ...any) bool {
	t.Helper()
	if value {
		return true
	}
	return fail(t, "Should be true", msgAndArgs...)
}

// False reports whether value is false.
func False(t TestingT, value bool, msgAndArgs ...any) bool {
	t.Helper()
	if !value {
		return true
	}
	return fail(t, "Should be false", msgAndArgs...)
}

func isNil(v any) bool {
	if v == nil {
		return true
	}

	r := reflect.ValueOf(v)
	//noinspection GoSwitchMissingCasesForIotaConsts
	switch r.Kind() {
	case reflect.Chan, reflect.Func, reflect.Interface, reflect.Map, reflect.Pointer, reflect.Slice:
		return r.IsNil()
	}
	return false
}

// Nil reports whether object is nil, including typed nil values.
func Nil(t TestingT, object any, msgAndArgs ...any) bool {
	t.Helper()
	if isNil(object) {
		return true
	}
	return fail(t, fmt.Sprintf("Expected nil, got (%T) %#v", object, object), msgAndArgs...)
}

// NotNil reports whether object is not nil.
func NotNil(t TestingT, object any, msgAndArgs ...any) bool {
	t.Helper()
	if !isNil(object) {
		return true
	}
	return fail(t, "Expected value not to be nil", msgAndArgs...)
}

func emptyValue(v reflect.Value) bool {
	if v.IsZero() {
		return true
	}

	//noinspection GoSwitchMissingCasesForIotaConsts
	switch v.Kind() {
	case reflect.Chan, reflect.Map, reflect.Slice:
		return v.Len() == 0
	case reflect.Pointer:
		return emptyValue(v.Elem())
	}
	return false
}

// Empty reports whether object has its zero value or no elements.
func Empty(t TestingT, object any, msgAndArgs ...any) bool {
	t.Helper()
	if object == nil || emptyValue(reflect.ValueOf(object)) {
		return true
	}
	return fail(t, fmt.Sprintf("Should be empty, but was %#v", object), msgAndArgs...)
}

// NotEmpty reports whether object is not empty.
func NotEmpty(t TestingT, object any, msgAndArgs ...any) bool {
	t.Helper()
	if object != nil && !emptyValue(reflect.ValueOf(object)) {
		return true
	}
	return fail(t, "Should not be empty", msgAndArgs...)
}

// NotZero reports whether object is not its type's zero value.
func NotZero(t TestingT, object any, msgAndArgs ...any) bool {
	t.Helper()
	if object != nil && !reflect.ValueOf(object).IsZero() {
		return true
	}
	return fail(t, fmt.Sprintf("Should not be zero, but was %#v", object), msgAndArgs...)
}

// Zero reports whether i is its type's zero value.
func Zero(t TestingT, i any, msgAndArgs ...any) bool {
	t.Helper()
	if i == nil || reflect.ValueOf(i).IsZero() {
		return true
	}
	return fail(t, fmt.Sprintf("Should be zero, but was %#v", i), msgAndArgs...)
}

func lengthOf(object any) (int, bool) {
	v := reflect.ValueOf(object)
	switch v.Kind() {
	case reflect.Array, reflect.Chan, reflect.Map, reflect.Slice, reflect.String:
		return v.Len(), true
	default:
		return 0, false
	}
}

// Len reports whether object has the requested length.
func Len(t TestingT, object any, length int, msgAndArgs ...any) bool {
	t.Helper()

	actual, ok := lengthOf(object)
	if ok && actual == length {
		return true
	}

	actualLength := "invalid"
	if ok {
		actualLength = fmt.Sprint(actual)
	}
	return fail(t, fmt.Sprintf("Length mismatch: expected %d, got %s", length, actualLength), msgAndArgs...)
}

func containsElement(s, elem any) (bool, bool) {
	v := reflect.ValueOf(s)
	if !v.IsValid() {
		return false, false
	}
	if v.Kind() == reflect.String {
		return true, strings.Contains(v.String(), reflect.ValueOf(elem).String())
	}
	if v.Kind() == reflect.Map {
		iter := v.MapRange()
		for iter.Next() {
			if reflect.DeepEqual(iter.Key().Interface(), elem) {
				return true, true
			}
		}
		return true, false
	}
	if v.Kind() != reflect.Array && v.Kind() != reflect.Slice {
		return false, false
	}
	for i := 0; i < v.Len(); i++ {
		if reflect.DeepEqual(v.Index(i).Interface(), elem) {
			return true, true
		}
	}
	return true, false
}

// Contains reports whether s contains item.
func Contains(t TestingT, s, item any, msgAndArgs ...any) bool {
	t.Helper()
	ok, found := containsElement(s, item)
	if ok && found {
		return true
	}
	return fail(t, fmt.Sprintf("Expected %#v to contain %#v", s, item), msgAndArgs...)
}

// NotContains reports whether s does not contain item.
func NotContains(t TestingT, s, item any, msgAndArgs ...any) bool {
	t.Helper()
	ok, found := containsElement(s, item)
	if ok && !found {
		return true
	}
	return fail(t, fmt.Sprintf("Expected %#v not to contain %#v", s, item), msgAndArgs...)
}

// Error reports whether err is non-nil.
func Error(t TestingT, err error, msgAndArgs ...any) bool {
	t.Helper()
	if err != nil {
		return true
	}
	return fail(t, "An error is expected but got nil", msgAndArgs...)
}

// NoError reports whether err is nil.
func NoError(t TestingT, err error, msgAndArgs ...any) bool {
	t.Helper()
	if err == nil {
		return true
	}
	return fail(t, fmt.Sprintf("Unexpected error: %v", err), msgAndArgs...)
}

// ErrorIs reports whether err or one of its wrapped errors matches target.
func ErrorIs(t TestingT, err, target error, msgAndArgs ...any) bool {
	t.Helper()
	if errors.Is(err, target) {
		return true
	}
	return fail(t, fmt.Sprintf("Expected error %v to match %v", err, target), msgAndArgs...)
}

// ErrorAs reports whether err or one of its wrapped errors matches target.
func ErrorAs(t TestingT, err error, target any, msgAndArgs ...any) bool {
	t.Helper()
	if errors.As(err, target) {
		return true
	}
	return fail(t, fmt.Sprintf("Expected error %v to match target", err), msgAndArgs...)
}

// ErrorContains reports whether the error text contains the requested text.
func ErrorContains(t TestingT, theError error, contains string, msgAndArgs ...any) bool {
	t.Helper()
	if theError != nil && strings.Contains(theError.Error(), contains) {
		return true
	}
	return fail(t, fmt.Sprintf("Expected error containing %q, got %v", contains, theError), msgAndArgs...)
}

// EqualError reports whether the error text equals errString.
func EqualError(t TestingT, theError error, errString string, msgAndArgs ...any) bool {
	t.Helper()
	if theError != nil && theError.Error() == errString {
		return true
	}
	return fail(t, fmt.Sprintf("Error mismatch: expected %q, got %v", errString, theError), msgAndArgs...)
}

// Same reports whether expected and actual are pointers to the same object.
func Same(t TestingT, expected, actual any, msgAndArgs ...any) bool {
	t.Helper()
	a, b := reflect.ValueOf(expected), reflect.ValueOf(actual)
	if !a.IsValid() || !b.IsValid() || a.Kind() != reflect.Pointer || b.Kind() != reflect.Pointer {
		return fail(t, "Both arguments must be pointers", msgAndArgs...)
	}
	if a.Type() == b.Type() && a.Pointer() == b.Pointer() {
		return true
	}
	return fail(t, "Expected values to reference the same object", msgAndArgs...)
}

// NotSame reports whether expected and actual are different pointers.
func NotSame(t TestingT, expected, actual any, msgAndArgs ...any) bool {
	t.Helper()
	a, b := reflect.ValueOf(expected), reflect.ValueOf(actual)
	if !a.IsValid() || !b.IsValid() || a.Kind() != reflect.Pointer || b.Kind() != reflect.Pointer {
		return fail(t, "Both arguments must be pointers", msgAndArgs...)
	}
	if a.Type() != b.Type() || a.Pointer() != b.Pointer() {
		return true
	}
	return fail(t, "Expected values not to reference the same object", msgAndArgs...)
}

func compare(a, b any) (int, bool) {
	x, y := reflect.ValueOf(a), reflect.ValueOf(b)
	if !x.IsValid() || !y.IsValid() || x.Kind() != y.Kind() {
		return 0, false
	}

	//noinspection GoSwitchMissingCasesForIotaConsts
	switch x.Kind() {
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return cmp.Compare(x.Int(), y.Int()), true
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr:
		return cmp.Compare(x.Uint(), y.Uint()), true
	case reflect.Float32, reflect.Float64:
		a, b := x.Float(), y.Float()
		if math.IsNaN(a) || math.IsNaN(b) {
			return 0, false
		}
		return cmp.Compare(a, b), true
	case reflect.String:
		return cmp.Compare(x.String(), y.String()), true
	}
	return 0, false
}

// Positive reports whether e is greater than zero.
func Positive(t TestingT, e any, msgAndArgs ...any) bool {
	t.Helper()
	if e == nil {
		return fail(t, "Can not compare nil", msgAndArgs...)
	}

	v := reflect.ValueOf(e)
	if !isSigned(v.Kind()) && !isUnsigned(v.Kind()) && !isFloat(v.Kind()) {
		return fail(t, "Can not compare non-numeric value", msgAndArgs...)
	}

	c, ok := compare(e, reflect.Zero(v.Type()).Interface())
	if ok && c > 0 {
		return true
	}
	return fail(t, fmt.Sprintf("Expected positive value, got %#v", e), msgAndArgs...)
}

// Less reports whether e1 is less than e2.
func Less(t TestingT, e1, e2 any, msgAndArgs ...any) bool {
	t.Helper()
	c, ok := compare(e1, e2)
	if ok && c < 0 {
		return true
	}
	return fail(t, fmt.Sprintf("Expected %#v to be less than %#v", e1, e2), msgAndArgs...)
}

// LessOrEqual reports whether e1 is less than or equal to e2.
func LessOrEqual(t TestingT, e1, e2 any, msgAndArgs ...any) bool {
	t.Helper()
	c, ok := compare(e1, e2)
	if ok && c <= 0 {
		return true
	}
	return fail(t, fmt.Sprintf("Expected %#v to be less than or equal to %#v", e1, e2), msgAndArgs...)
}

// GreaterOrEqual reports whether e1 is greater than or equal to e2.
func GreaterOrEqual(t TestingT, e1, e2 any, msgAndArgs ...any) bool {
	t.Helper()
	c, ok := compare(e1, e2)
	if ok && c >= 0 {
		return true
	}
	return fail(t, fmt.Sprintf("Expected %#v to be greater than or equal to %#v", e1, e2), msgAndArgs...)
}

// Greater reports whether e1 is greater than e2.
func Greater(t TestingT, e1, e2 any, msgAndArgs ...any) bool {
	t.Helper()
	c, ok := compare(e1, e2)
	if ok && c > 0 {
		return true
	}
	return fail(t, fmt.Sprintf("Expected %#v to be greater than %#v", e1, e2), msgAndArgs...)
}

// WithinDuration reports whether expected and actual differ by at most delta.
func WithinDuration(t TestingT, expected, actual time.Time, delta time.Duration, msgAndArgs ...any) bool {
	t.Helper()
	if expected.Sub(actual).Abs() <= delta {
		return true
	}
	return fail(t, fmt.Sprintf("Times %v and %v differ by more than %v", expected, actual, delta), msgAndArgs...)
}

// Regexp reports whether rx matches str. rx may be a pattern string or compiled regexp.
func Regexp(t TestingT, rx, str any, msgAndArgs ...any) bool {
	t.Helper()

	var re *regexp.Regexp
	switch pattern := rx.(type) {
	case string:
		var err error
		re, err = regexp.Compile(pattern)
		if err != nil {
			return fail(t, fmt.Sprintf("Invalid regexp %q: %v", pattern, err), msgAndArgs...)
		}
	case *regexp.Regexp:
		re = pattern
	default:
		return fail(t, fmt.Sprintf("Invalid regexp type %T", rx), msgAndArgs...)
	}

	if re == nil {
		return fail(t, "Regexp is nil", msgAndArgs...)
	}

	switch value := str.(type) {
	case []byte:
		if re.Match(value) {
			return true
		}
	case string:
		if re.MatchString(value) {
			return true
		}
	default:
		if re.MatchString(fmt.Sprint(value)) {
			return true
		}
	}

	return fail(t, fmt.Sprintf("Expected %q to match %v", str, rx), msgAndArgs...)
}

// JSONEq reports whether expected and actual contain equivalent JSON values.
func JSONEq(t TestingT, expected, actual string, msgAndArgs ...any) bool {
	t.Helper()

	var expectedValue, actualValue any
	if err := json.Unmarshal([]byte(expected), &expectedValue); err != nil {
		return fail(t, fmt.Sprintf("Invalid expected JSON: %v", err), msgAndArgs...)
	}
	if err := json.Unmarshal([]byte(actual), &actualValue); err != nil {
		return fail(t, fmt.Sprintf("Invalid actual JSON: %v", err), msgAndArgs...)
	}

	if reflect.DeepEqual(expectedValue, actualValue) {
		return true
	}

	return fail(t, fmt.Sprintf("JSON values are not equivalent: expected %s, actual %s", expected, actual), msgAndArgs...)
}

func toFloat(value any) (float64, bool) {
	v := reflect.ValueOf(value)
	if !v.IsValid() {
		return 0, false
	}
	switch {
	case isSigned(v.Kind()):
		return float64(v.Int()), true
	case isUnsigned(v.Kind()):
		return float64(v.Uint()), true
	case isFloat(v.Kind()):
		return v.Float(), true
	default:
		return 0, false
	}
}

// InDelta reports whether expected and actual differ by at most delta.
func InDelta(t TestingT, expected, actual any, delta float64, msgAndArgs ...any) bool {
	t.Helper()
	e, eOK := toFloat(expected)
	a, aOK := toFloat(actual)
	if !eOK || !aOK || delta < 0 || math.IsNaN(delta) || math.IsNaN(e) || math.IsNaN(a) {
		return fail(t, "Parameters must be numeric and not NaN, with a non-negative delta", msgAndArgs...)
	}
	if e == a || math.Abs(e-a) <= delta {
		return true
	}
	return fail(t, fmt.Sprintf("Expected %v and %v to differ by at most %v", expected, actual, delta), msgAndArgs...)
}

// NotPanics reports whether f returns without panicking.
func NotPanics(t TestingT, f func(), msgAndArgs ...any) bool {
	t.Helper()

	didPanic := true
	var value any
	var stack []byte
	func() {
		defer func() {
			value = recover()
			if didPanic {
				stack = debug.Stack()
			}
		}()
		f()
		didPanic = false
	}()

	if !didPanic {
		return true
	}

	return fail(t, fmt.Sprintf("Function panicked: %v\n%s", value, stack), msgAndArgs...)
}

// Eventually reports whether condition becomes true before waitFor expires.
func Eventually(t TestingT, condition func() bool, waitFor, tick time.Duration, msgAndArgs ...any) bool {
	t.Helper()
	timer := time.NewTimer(waitFor)
	defer timer.Stop()

	ticker := time.NewTicker(tick)
	defer ticker.Stop()

	ch := make(chan bool, 1)
	go func() { ch <- condition() }()

	var tickC <-chan time.Time
	for {
		select {
		case ok := <-ch:
			if ok {
				return true
			}
			tickC = ticker.C
		case <-tickC:
			tickC = nil
			go func() { ch <- condition() }()
		case <-timer.C:
			return fail(t, "Condition never satisfied", msgAndArgs...)
		}
	}
}
