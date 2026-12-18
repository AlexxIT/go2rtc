package homekit

import (
	"bufio"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/AlexxIT/go2rtc/pkg/hap"
	"github.com/AlexxIT/go2rtc/pkg/hap/camera"
	"github.com/stretchr/testify/require"
)

func newEventServer() *server {
	acc := camera.NewAccessory("a", "b", "c", "d", "e")
	camera.AddSpeaker(acc)
	camera.AddMotionSensor(acc)
	camera.AddDoorbell(acc)
	return &server{stream: "test", accessory: acc}
}

// readEvent reads one EVENT/1.0 message from the pipe and returns its characteristics.
func readEvent(t *testing.T, r io.Reader) []hap.JSONCharacter {
	br := bufio.NewReader(r)
	line, err := br.ReadString('\n')
	require.NoError(t, err)
	require.True(t, strings.HasPrefix(line, "EVENT/1.0 200"), line)
	// reuse the HTTP parser for headers and body
	res, err := http.ReadResponse(bufio.NewReader(io.MultiReader(strings.NewReader("HTTP/1.0 200 OK\r\n"), br)), nil)
	require.NoError(t, err)
	var v hap.JSONCharacters
	require.NoError(t, json.NewDecoder(res.Body).Decode(&v))
	return v.Value
}

func TestEventServicesIIDsStable(t *testing.T) {
	srv := newEventServer()
	// existing services keep their IIDs; new ones are derived from their own type
	require.NotNil(t, srv.accessory.GetCharacter("11A"))
	m := srv.accessory.GetCharacter(camera.TypeMotionDetected)
	d := srv.accessory.GetCharacter(camera.TypeProgrammableSwitchEvent)
	require.NotNil(t, m)
	require.NotNil(t, d)
	require.NotEqual(t, m.IID, d.IID)
	require.Equal(t, camera.NullValue, d.Value, "doorbell reads return null")
}

func TestEventMotionAndDoorbell(t *testing.T) {
	srv := newEventServer()
	m := srv.accessory.GetCharacter(camera.TypeMotionDetected)
	d := srv.accessory.GetCharacter(camera.TypeProgrammableSwitchEvent)

	// nobody subscribed: no error, zero listeners
	n, err := srv.trigger("motion", true)
	require.NoError(t, err)
	require.Equal(t, 0, n)

	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()

	srv.SetEvent(a, 1, m.IID, true)
	srv.SetEvent(a, 1, d.IID, true)

	done := make(chan []hap.JSONCharacter, 3)
	go func() {
		for i := 0; i < 3; i++ {
			done <- readEvent(t, b)
		}
	}()

	n, err = srv.trigger("motion", true)
	require.NoError(t, err)
	require.Equal(t, 1, n)
	ev := <-done
	require.Equal(t, m.IID, ev[0].IID)
	require.EqualValues(t, 1, ev[0].Value)

	_, err = srv.trigger("motion", false)
	require.NoError(t, err)
	ev = <-done
	require.EqualValues(t, 0, ev[0].Value, "motion off must carry value 0")

	_, err = srv.trigger("doorbell", true)
	require.NoError(t, err)
	ev = <-done
	require.Equal(t, d.IID, ev[0].IID)
	require.EqualValues(t, 0, ev[0].Value, "single press")
	require.Equal(t, camera.NullValue, d.Value, "value reset to null after the press")

	// unsubscribe
	srv.SetEvent(a, 1, m.IID, false)
	n, _ = srv.trigger("motion", true)
	require.Equal(t, 0, n)
}

func TestEventDisabledService(t *testing.T) {
	acc := camera.NewAccessory("a", "b", "c", "d", "e")
	srv := &server{stream: "x", accessory: acc}
	_, err := srv.trigger("motion", true)
	require.ErrorIs(t, err, errNoService)
	_, err = srv.trigger("siren", true)
	require.Error(t, err)
	_, err = (&server{}).trigger("motion", true)
	require.ErrorIs(t, err, errNoService)
}

func TestApiHomekitEventLoopbackOnly(t *testing.T) {
	if servers == nil {
		servers = map[string]*server{}
	}
	servers["evtest"] = newEventServer()
	defer delete(servers, "evtest")

	do := func(method, remote, query string) int {
		r := httptest.NewRequest(method, "/api/homekit/event?"+query, nil)
		r.RemoteAddr = remote
		w := httptest.NewRecorder()
		apiHomekitEvent(w, r)
		return w.Code
	}

	require.Equal(t, http.StatusForbidden, do("POST", "192.0.2.19:5000", "id=evtest&type=motion"))
	require.Equal(t, http.StatusMethodNotAllowed, do("GET", "127.0.0.1:5000", "id=evtest&type=motion"))
	require.Equal(t, http.StatusNotFound, do("POST", "127.0.0.1:5000", "id=nope&type=motion"))
	require.Equal(t, http.StatusBadRequest, do("POST", "127.0.0.1:5000", "id=evtest&type=siren"))
	require.Equal(t, http.StatusOK, do("POST", "127.0.0.1:5000", "id=evtest&type=motion&state=on"))
	require.Equal(t, http.StatusOK, do("POST", "[::1]:5000", "id=evtest&type=doorbell"))
}

// Apple Home rejects an accessory when a readable characteristic has no "value" key.
func TestAccessoryJSONHasValueForReadable(t *testing.T) {
	srv := newEventServer()
	b, err := json.Marshal(hap.JSONAccessories{Value: []*hap.Accessory{srv.accessory}})
	require.NoError(t, err)

	var v struct {
		Accessories []struct {
			Services []struct {
				Type  string                       `json:"type"`
				Chars []map[string]json.RawMessage `json:"characteristics"`
			} `json:"services"`
		} `json:"accessories"`
	}
	require.NoError(t, json.Unmarshal(b, &v))

	found := false
	for _, svc := range v.Accessories[0].Services {
		for _, c := range svc.Chars {
			var perms []string
			require.NoError(t, json.Unmarshal(c["perms"], &perms))
			readable := false
			for _, p := range perms {
				if p == "pr" {
					readable = true
				}
			}
			if !readable {
				continue
			}
			_, ok := c["value"]
			require.True(t, ok, "service %s char %s has no value key", svc.Type, string(c["type"]))
			if string(c["type"]) == `"73"` {
				require.Equal(t, "null", string(c["value"]))
				found = true
			}
		}
	}
	require.True(t, found, "doorbell characteristic present")
}
