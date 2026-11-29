package homekit

import (
	"bufio"
	"bytes"
	"crypto/ed25519"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/hap"
	"github.com/AlexxIT/go2rtc/pkg/hap/camera"
	"github.com/AlexxIT/go2rtc/pkg/srtp"
	"github.com/stretchr/testify/require"
)

// Model a camera that keeps its stream reserved after the HAP connection closes.
func TestProducerReleasesHomeKitStream(t *testing.T) {
	for _, mode := range []string{"stop", "failed start", "stop during setup", "mjpeg", "recovery"} {
		t.Run(mode, func(t *testing.T) {
			failStart := mode == "failed start"
			acc := camera.NewAccessory("test", "camera", "test", "1", "1")
			service := acc.GetService("110")
			status := service.GetCharacter(camera.TypeStreamingStatus)
			setup := service.GetCharacter(camera.TypeSetupEndpoints)
			selected := service.GetCharacter(camera.TypeSelectedStreamConfiguration)
			var ends atomic.Int32
			var reserved atomic.Bool
			var rejectEnd atomic.Bool
			var mu sync.Mutex
			var activeID string
			requested := make(chan struct{})
			unblock := make(chan struct{}, 1)
			_, deviceKey, _ := ed25519.GenerateKey(nil)
			_, clientKey, _ := ed25519.GenerateKey(nil)
			server := &hap.Server{DeviceID: "test-camera", DevicePrivate: deviceKey}
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				body, err := io.ReadAll(r.Body)
				if err != nil {
					t.Error(err)
					return
				}
				r.Body = io.NopCloser(bytes.NewReader(body))
				conn, rw, err := w.(http.Hijacker).Hijack()
				if err != nil {
					t.Error(err)
					return
				}
				defer conn.Close()
				rw.Reader = bufio.NewReader(conn)
				conn.SetDeadline(time.Now().Add(5 * time.Second))
				_, key, err := server.PairVerify(r, rw)
				if err != nil {
					t.Error(err)
					return
				}
				secure, err := hap.NewConn(conn, rw, key, false)
				if err != nil {
					t.Error(err)
					return
				}
				reader := bufio.NewReader(secure)
				writer := bufio.NewWriter(secure)
				for {
					req, err := http.ReadRequest(reader)
					if err != nil {
						if err != io.EOF {
							t.Error(err)
						}
						return
					}
					code := http.StatusOK
					var body any
					mu.Lock()
					switch req.URL.Path {
					case hap.PathResource:
						mu.Unlock()
						close(requested)
						<-unblock
						return
					case hap.PathAccessories:
						body = hap.JSONAccessories{Value: []*hap.Accessory{acc}}
					case hap.PathCharacteristics:
						if req.Method == "GET" {
							var iid uint64
							fmt.Sscanf(req.URL.Query().Get("id"), "1.%d", &iid)
							body = hap.JSONCharacters{Value: []hap.JSONCharacter{{AID: 1, IID: iid, Value: acc.GetCharacterByID(iid).Value}}}
						} else {
							var v hap.JSONCharacters
							if err = json.NewDecoder(req.Body).Decode(&v); err != nil {
								mu.Unlock()
								t.Error(err)
								return
							}
							code = http.StatusNoContent
							for _, v := range v.Value {
								ch := acc.GetCharacterByID(v.IID)
								ch.Value = v.Value
								if ch == setup {
									var offer camera.SetupEndpointsRequest
									if err = ch.ReadTLV8(&offer); err != nil {
										mu.Unlock()
										t.Error(err)
										return
									}
									reserved.Store(true)
									activeID = offer.SessionID
									status.Write(camera.StreamingStatus{Status: camera.StreamingStatusInUse})
									setup.Write(camera.SetupEndpointsResponse{SessionID: offer.SessionID, Address: offer.Address, VideoCrypto: offer.VideoCrypto, AudioCrypto: offer.AudioCrypto, VideoSSRC: 1, AudioSSRC: 2})
									if mode == "stop during setup" {
										mu.Unlock()
										close(requested)
										<-unblock
										return
									}
								} else if ch == selected {
									var config camera.SelectedStreamConfiguration
									if err = ch.ReadTLV8(&config); err != nil {
										mu.Unlock()
										t.Error(err)
										return
									}
									if config.Control.Command == camera.SessionCommandEnd {
										if mode == "stop" {
											close(requested)
											<-unblock
										}
										ends.Add(1)
										if rejectEnd.Load() || config.Control.SessionID != activeID {
											code = http.StatusMultiStatus
											body = hap.JSONCharacters{Value: []hap.JSONCharacter{{AID: 1, IID: ch.IID, Status: -70402}}}
											continue
										}
										reserved.Store(false)
										status.Write(camera.StreamingStatus{Status: camera.StreamingStatusAvailable})
									} else if failStart {
										code = http.StatusInternalServerError
									}
								}
							}
						}
					}
					req.Body.Close()
					data, _ := json.Marshal(body)
					mu.Unlock()
					if code == http.StatusNoContent {
						data = nil
					}
					if err = hap.WriteResponse(writer, code, hap.MimeJSON, data); err != nil {
						t.Error(err)
						return
					}
				}
			}))
			defer srv.Close()
			defer close(unblock)
			url := fmt.Sprintf("homekit://%s?device_id=test-camera&device_public=%x&client_id=test-client&client_private=%x", strings.TrimPrefix(srv.URL, "http://"), deviceKey[32:], clientKey)
			if mode == "recovery" {
				store := make(testSessionStore)
				start := func(store testSessionStore) (*Client, error) {
					h, err := hap.Dial(url)
					if err != nil {
						t.Fatal(err)
					}
					video := &srtp.Session{Local: &srtp.Endpoint{Addr: "127.0.0.1", Port: 1234}}
					audio := &srtp.Session{Local: &srtp.Endpoint{Addr: "127.0.0.1", Port: 1234}}
					stream, err := camera.NewStreamWithState(h, &camera.VideoCodecConfiguration{}, &camera.AudioCodecConfiguration{}, video, audio, 0, store)
					if err != nil {
						_ = h.Close()
						return nil, err
					}
					p := &Client{Connection: core.Connection{Transport: h}, hap: h, stream: stream}
					t.Cleanup(func() { _ = p.Stop() })
					return p, nil
				}
				p, err := start(store)
				if err != nil {
					t.Fatal(err)
				}
				if _, err := start(store); err == nil || ends.Load() != 0 {
					t.Fatalf("reclaimed a live reservation: err=%v end commands=%d", err, ends.Load())
				}
				rejectEnd.Store(true)
				if err := p.Stop(); err == nil || !reserved.Load() || ends.Load() != 1 {
					t.Fatalf("expected rejected release: err=%v reserved=%v end commands=%d", err, reserved.Load(), ends.Load())
				}
				rejectEnd.Store(false)
				if _, err := start(make(testSessionStore)); err == nil || ends.Load() != 1 {
					t.Fatalf("reclaimed an untracked reservation: err=%v end commands=%d", err, ends.Load())
				}

				mu.Lock()
				savedSetup, savedSelected := setup.Value, selected.Value
				_ = setup.Write(camera.SetupEndpointsResponse{SessionID: "foreign-session!"})
				mu.Unlock()
				if _, err := start(store); err == nil || ends.Load() != 1 {
					t.Fatalf("touched a different session: err=%v end commands=%d", err, ends.Load())
				}
				mu.Lock()
				setup.Value = savedSetup
				_ = selected.Write(camera.SelectedStreamConfiguration{Control: camera.SessionControl{SessionID: "foreign-session!", Command: camera.SessionCommandStart}})
				mu.Unlock()
				if _, err := start(store); err == nil || ends.Load() != 1 {
					t.Fatalf("touched an inconsistent session: err=%v end commands=%d", err, ends.Load())
				}
				mu.Lock()
				selected.Value = savedSelected
				mu.Unlock()

				p, err = start(store)
				if err != nil || ends.Load() != 2 {
					t.Fatalf("failed to recover owned reservation: err=%v end commands=%d", err, ends.Load())
				}
				if err := p.Stop(); err != nil || reserved.Load() || ends.Load() != 3 {
					t.Fatalf("failed to release recovered stream: err=%v reserved=%v end commands=%d", err, reserved.Load(), ends.Load())
				}
				return
			}
			if mode == "stop" || mode == "stop during setup" || mode == "mjpeg" {
				udp := srtp.NewServer("127.0.0.1:0")
				client, err := Dial(url, udp)
				require.NoError(t, err)
				t.Cleanup(func() { _ = client.Stop() })
				medias := client.GetMedias()
				require.NotEmpty(t, medias)
				media := medias[0]
				if mode == "mjpeg" {
					media = medias[len(medias)-1]
				}
				_, err = client.GetTrack(media, media.Codecs[0])
				require.NoError(t, err)

				waitForRequest := func() {
					t.Helper()
					select {
					case <-requested:
					case <-time.After(time.Second):
						t.Fatal("camera did not receive the request")
					}
				}
				running := make(chan error, 1)
				go func() { running <- client.Start() }()
				if mode == "stop" {
					require.Eventually(t, func() bool { return udp.GetSession(1) != nil }, time.Second, time.Millisecond)
				} else {
					waitForRequest()
				}
				stopped := make(chan error, 1)
				go func() { stopped <- client.Stop() }()
				select {
				case err := <-running:
					if mode == "stop during setup" {
						require.ErrorIs(t, err, net.ErrClosed)
					} else {
						require.NoError(t, err)
					}
				case <-time.After(time.Second):
					t.Fatal("Stop did not unblock Start")
				}
				if mode == "stop" {
					// Start must return even while the camera hasn't
					// acknowledged the end command.
					waitForRequest()
				}
				unblock <- struct{}{}
				require.NoError(t, <-stopped)
				require.NoError(t, client.Stop())
				require.ErrorIs(t, client.Start(), net.ErrClosed)
				require.Nil(t, udp.GetSession(1))
				require.Nil(t, udp.GetSession(2))
				if mode == "stop" {
					require.EqualValues(t, 1, ends.Load())
					require.False(t, reserved.Load())
				}
				return
			}

			h, err := hap.Dial(url)
			if err != nil {
				t.Fatal(err)
			}
			defer h.Close()
			video := &srtp.Session{Local: &srtp.Endpoint{Addr: "127.0.0.1", Port: 1234}}
			audio := &srtp.Session{Local: &srtp.Endpoint{Addr: "127.0.0.1", Port: 1234}}
			_, err = camera.NewStream(h, &camera.VideoCodecConfiguration{}, &camera.AudioCodecConfiguration{}, video, audio, 0)
			require.Error(t, err, "expected failed start")
			if reserved.Load() || ends.Load() != 1 {
				t.Fatalf("camera slot leaked: reserved=%v end commands=%d", reserved.Load(), ends.Load())
			}
		})
	}
}

type testSessionStore map[string]*testSessionLock

func (s testSessionStore) TryLockSession(key string) (camera.SessionLock, bool) {
	lock := s[key]
	if lock == nil {
		lock = &testSessionLock{}
		s[key] = lock
	}
	if lock.held {
		return nil, true
	}
	lock.held = true
	return lock, false
}

type testSessionLock struct {
	id   string
	held bool
}

func (l *testSessionLock) Owns(id string) bool { return l.id == id }

func (l *testSessionLock) Save(id string) error {
	l.id = id
	return nil
}

func (l *testSessionLock) Close() { l.held = false }
