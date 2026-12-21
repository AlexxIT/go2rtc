package webrtc

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/AlexxIT/go2rtc/pkg/webrtc"
	"github.com/AlexxIT/go2rtc/pkg/xnet/websocket"
	pion "github.com/pion/webrtc/v4"
)

// silentSignaling reads all messages and never answers, as for an offline
// camera. closed is closed when the client closes its websocket.
func silentSignaling(t *testing.T) (wsURL string, closed <-chan struct{}) {
	ch := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Upgrade(w, r, nil)
		if err != nil {
			t.Errorf("upgrade: %v", err)
			return
		}
		defer conn.Close()
		for {
			if _, _, err := conn.ReadMessage(); err != nil {
				close(ch)
				return
			}
		}
	}))
	t.Cleanup(srv.Close)
	return "ws" + strings.TrimPrefix(srv.URL, "http"), ch
}

func shortConnectTimeout(t *testing.T) {
	old := connectTimeout
	connectTimeout = 200 * time.Millisecond
	t.Cleanup(func() { connectTimeout = old })
}

func TestClientsTimeoutWithNoAnswer(t *testing.T) {
	if PeerConnection == nil {
		PeerConnection = func(bool) (*pion.PeerConnection, error) {
			api, err := webrtc.NewAPI()
			if err != nil {
				return nil, err
			}
			return api.NewPeerConnection(pion.Configuration{})
		}
		t.Cleanup(func() { PeerConnection = nil })
	}

	clients := map[string]func(string) error{
		"go2rtc": func(u string) error {
			_, err := go2rtcClient(u)
			return err
		},
		"openipc": func(u string) error {
			_, err := openIPCClient(u, url.Values{})
			return err
		},
	}

	for name, dial := range clients {
		t.Run(name, func(t *testing.T) {
			shortConnectTimeout(t)
			wsURL, closed := silentSignaling(t)

			done := make(chan error, 1)
			go func() { done <- dial(wsURL) }()

			select {
			case err := <-done:
				if err == nil {
					t.Fatal("dial returned no error")
				}
				if name == "openipc" && !errors.Is(err, errConnectTimeout) {
					t.Fatalf("err = %v, want errConnectTimeout", err)
				}
				if name == "go2rtc" && !errors.Is(err, os.ErrDeadlineExceeded) {
					t.Fatalf("err = %v, want a read deadline error", err)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("dial did not return")
			}

			select {
			case <-closed:
			case <-time.After(5 * time.Second):
				t.Fatal("websocket not closed after the timeout")
			}
		})
	}
}
