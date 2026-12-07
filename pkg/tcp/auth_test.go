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
	if !(empty) {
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
	if !(valid) {
		t.Fatalf("valid = false, want true")
	}
}
