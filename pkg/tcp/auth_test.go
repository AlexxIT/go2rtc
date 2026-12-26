package tcp

import (
	"net/url"
	"testing"
)

func TestAuthValidate(t *testing.T) {
	auth := NewAuth(url.UserPassword("admin", "secret"))

	req := &Request{Header: map[string][]string{}}
	valid, empty := auth.Validate(req)
	if valid {
		t.Fatalf("valid = true, want false")
	}
	if !empty {
		t.Fatalf("empty = false, want true")
	}

	req.Header.Set("Authorization", "Basic "+B64("admin", "wrong"))
	valid, empty = auth.Validate(req)
	if valid {
		t.Fatalf("valid = true, want false")
	}
	if empty {
		t.Fatalf("empty = true, want false")
	}

	req.Header.Set("Authorization", "Basic "+B64("admin", "secret"))
	valid, _ = auth.Validate(req)
	if !valid {
		t.Fatalf("valid = false, want true")
	}
}

func TestAuthValidateEscapedLogin(t *testing.T) {
	for header, want := range map[string]bool{
		"Basic " + B64("me", "p@ss/1"):     true,
		"Basic " + B64("me", "p%40ss%2F1"): true,
		"Basic " + B64("me", "p%40ss/1"):   false,
		"Basic " + B64("me", "pass"):       false,
		"Basic ":                           false,
	} {
		a := NewAuth(url.UserPassword("me", "p@ss/1"))
		req := &Request{Header: map[string][]string{"Authorization": {header}}}
		if valid, empty := a.Validate(req); valid != want || empty {
			t.Errorf("%q: valid=%v empty=%v, want %v false", header, valid, empty, want)
		}
	}
}
