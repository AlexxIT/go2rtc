package srtp

import "testing"

func TestDelSessionAfterReplacement(t *testing.T) {
	server := NewServer("127.0.0.1:0")
	old := &Session{Remote: &Endpoint{SSRC: 42}}
	current := &Session{Remote: &Endpoint{SSRC: 42}}
	server.sessions[42] = current
	server.DelSession(old)
	if server.GetSession(42) != current {
		t.Fatal("ending an old session removed its replacement")
	}
	server.DelSession(current)
	if server.GetSession(42) != nil {
		t.Fatal("current session still registered")
	}
}
