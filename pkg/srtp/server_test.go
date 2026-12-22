package srtp

import "testing"

func TestDelSessionKeepsRegisteredSession(t *testing.T) {
	const ssrc = 1
	registered := &Session{Remote: &Endpoint{SSRC: ssrc}}
	server := &Server{sessions: map[uint32]*Session{ssrc: registered}}

	server.DelSession(nil)
	server.DelSession(&Session{})
	server.DelSession(&Session{Remote: &Endpoint{SSRC: ssrc}})
	if server.GetSession(ssrc) != registered {
		t.Fatal("removing an unregistered session discarded the active session")
	}
	server.DelSession(registered)
	if server.GetSession(ssrc) != nil {
		t.Fatal("registered session was not removed")
	}
}
