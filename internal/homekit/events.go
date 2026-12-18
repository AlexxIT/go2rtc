package homekit

import (
	"errors"
	"net"
	"net/http"
	"strconv"

	"github.com/AlexxIT/go2rtc/pkg/hap"
	"github.com/AlexxIT/go2rtc/pkg/hap/camera"
)

// SetEvent registers or removes an Apple Home connection as a listener of a characteristic.
func (s *server) SetEvent(conn net.Conn, aid uint8, iid uint64, on bool) {
	if s.accessory == nil {
		return
	}
	char := s.accessory.GetCharacterByID(iid)
	if char == nil {
		return
	}

	s.evMu.Lock()
	if on {
		char.AddListener(conn)
	} else {
		char.RemoveListener(conn)
	}
	n := char.Listeners()
	s.evMu.Unlock()

	log.Debug().Str("stream", s.stream).Msgf("[homekit] events %s type=%s on=%t listeners=%d", conn.RemoteAddr(), char.Type, on, n)
}

var errNoService = errors.New("homekit: service not enabled for this accessory")

// trigger sets motion on/off or presses the doorbell and notifies subscribed Apple Home connections.
// It returns how many connections were subscribed.
func (s *server) trigger(kind string, on bool) (int, error) {
	if s.accessory == nil {
		return 0, errNoService
	}

	var char *hap.Character
	switch kind {
	case "motion":
		char = s.accessory.GetCharacter(camera.TypeMotionDetected)
	case "doorbell":
		char = s.accessory.GetCharacter(camera.TypeProgrammableSwitchEvent)
	default:
		return 0, errors.New("homekit: unknown event type: " + kind)
	}
	if char == nil {
		return 0, errNoService
	}

	s.evMu.Lock()
	defer s.evMu.Unlock()

	switch kind {
	case "motion":
		if on {
			char.Value = 1
		} else {
			char.Value = 0
		}
	case "doorbell":
		char.Value = 0 // single press
	}

	n := char.Listeners()
	err := char.NotifyListeners(nil)

	if kind == "doorbell" {
		char.Value = camera.NullValue // reads must return null, the press is only an event
	}
	return n, err
}

// apiHomekitEvent: POST /api/homekit/event?id=<stream>&type=motion|doorbell[&state=on|off]
// Only accepted from the same machine, so it can be allowed in allow_paths without LAN exposure.
func apiHomekitEvent(w http.ResponseWriter, r *http.Request) {
	if r.Method != "POST" {
		http.Error(w, "", http.StatusMethodNotAllowed)
		return
	}
	if !isLoopback(r.RemoteAddr) {
		http.Error(w, "", http.StatusForbidden)
		return
	}

	q := r.URL.Query()
	id, kind := q.Get("id"), q.Get("type")

	srv := servers[id]
	if srv == nil {
		http.Error(w, "server not found", http.StatusNotFound)
		return
	}

	on := q.Get("state") != "off"
	n, err := srv.trigger(kind, on)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	log.Info().Str("stream", id).Msgf("[homekit] event type=%s on=%t listeners=%d", kind, on, n)
	_, _ = w.Write([]byte(strconv.Itoa(n)))
}

func isLoopback(remoteAddr string) bool {
	host, _, err := net.SplitHostPort(remoteAddr)
	if err != nil {
		return false
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}
