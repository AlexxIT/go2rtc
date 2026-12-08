// Author: Sergei "svk" Krashevich <svk@svk.su>
package hksv

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/hap"
	"github.com/AlexxIT/go2rtc/pkg/hap/camera"
	"github.com/AlexxIT/go2rtc/pkg/hap/hds"
	"github.com/AlexxIT/go2rtc/pkg/hap/tlv8"
	"github.com/pion/rtp"
	"github.com/rs/zerolog"
)

// --- Mock implementations ---

type mockStreamProvider struct {
	mu        sync.Mutex
	consumers map[string][]core.Consumer
	addErr    error
}

func newMockStreamProvider() *mockStreamProvider {
	return &mockStreamProvider{consumers: make(map[string][]core.Consumer)}
}

func (m *mockStreamProvider) AddConsumer(streamName string, consumer core.Consumer) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.addErr != nil {
		return m.addErr
	}
	m.consumers[streamName] = append(m.consumers[streamName], consumer)
	return nil
}

func (m *mockStreamProvider) RemoveConsumer(streamName string, consumer core.Consumer) {
	m.mu.Lock()
	defer m.mu.Unlock()
	cs := m.consumers[streamName]
	for i, c := range cs {
		if c == consumer {
			m.consumers[streamName] = append(cs[:i], cs[i+1:]...)
			return
		}
	}
}

func (m *mockStreamProvider) count(streamName string) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.consumers[streamName])
}

type mockPairingStore struct {
	mu    sync.Mutex
	saved map[string][]string
	chars map[string]bool
	err   error
}

func newMockPairingStore() *mockPairingStore {
	return &mockPairingStore{saved: make(map[string][]string), chars: make(map[string]bool)}
}

func (m *mockPairingStore) SavePairings(streamName string, pairings []string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.err != nil {
		return m.err
	}
	cp := make([]string, len(pairings))
	copy(cp, pairings)
	m.saved[streamName] = cp
	return nil
}

func (m *mockPairingStore) get(streamName string) []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.saved[streamName]
}

func (m *mockPairingStore) SaveCharacteristic(streamName, charType string, value bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.err != nil {
		return m.err
	}
	m.chars[streamName+"/"+charType] = value
	return nil
}

func (m *mockPairingStore) getChar(streamName, charType string) (bool, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	v, ok := m.chars[streamName+"/"+charType]
	return v, ok
}

type mockSnapshotProvider struct {
	data   []byte
	err    error
	called bool
	width  int
	height int
}

func (m *mockSnapshotProvider) GetSnapshot(streamName string, width, height int) ([]byte, error) {
	m.called = true
	m.width = width
	m.height = height
	return m.data, m.err
}

type mockLiveStreamHandler struct {
	setupCalled  bool
	startCalled  bool
	stopCalled   bool
	setupErr     error
	startErr     error
	endpointsVal any
}

func (m *mockLiveStreamHandler) SetupEndpoints(conn net.Conn, offer *camera.SetupEndpointsRequest) (any, error) {
	m.setupCalled = true
	return "setup-resp", m.setupErr
}
func (m *mockLiveStreamHandler) GetEndpointsResponse() any {
	return m.endpointsVal
}
func (m *mockLiveStreamHandler) StartStream(streamName string, conf *camera.SelectedStreamConfiguration, connTracker ConnTracker) error {
	m.startCalled = true
	return m.startErr
}
func (m *mockLiveStreamHandler) StopStream(sessionID string, connTracker ConnTracker) error {
	m.stopCalled = true
	return nil
}

// --- Test helpers ---

func newTestServer(t *testing.T, opts ...func(*Config)) *Server {
	t.Helper()
	streams := newMockStreamProvider()
	cfg := Config{
		StreamName: "test-camera",
		Pin:        "27041991",
		HKSV:       true,
		Streams:    streams,
		Logger:     zerolog.Nop(),
		Port:       0,
	}
	for _, opt := range opts {
		opt(&cfg)
	}
	srv, err := NewServer(cfg)
	if err := err; err != nil {
		t.Fatalf("NoError: %v", err)
	}
	return srv
}

// ====================================================================
// NewServer
// ====================================================================

func TestNewServer_MinimalHKSV(t *testing.T) {
	streams := newMockStreamProvider()
	srv, err := NewServer(Config{
		StreamName: "cam1",
		Pin:        "27041991",
		HKSV:       true,
		Streams:    streams,
		Logger:     zerolog.Nop(),
	})
	if err := err; err != nil {
		t.Fatalf("NoError: %v", err)
	}
	if srv == nil {
		t.Fatalf("NotNil:  srv")
	}

	if want, got := "cam1", srv.StreamName(); !reflect.DeepEqual(got, want) {
		t.Fatalf("Equal: got %#v, want %#v", got, want)
	}
	if srv.Accessory() == nil {
		t.Fatalf("NotNil:  srv.Accessory()")
	}
	if srv.MDNSEntry() == nil {
		t.Fatalf("NotNil:  srv.MDNSEntry()")
	}

	// Verify mDNS entry fields
	mdns := srv.MDNSEntry()
	if len(mdns.Name) == 0 {
		t.Fatalf("NotEmpty:  mdns.Name")
	}
	if want, got := hap.CategoryCamera, mdns.Info[hap.TXTCategory]; !reflect.DeepEqual(got, want) {
		t.Fatalf("Equal: got %#v, want %#v", got, want)
	}
	if want, got := hap.StatusNotPaired, mdns.Info[hap.TXTStatusFlags]; !reflect.DeepEqual(got, want) {
		t.Fatalf("Equal: got %#v, want %#v", got, want)
	}
}

func TestNewServer_DefaultPin(t *testing.T) {
	srv, err := NewServer(Config{
		StreamName: "cam1",
		HKSV:       true,
		Streams:    newMockStreamProvider(),
		Logger:     zerolog.Nop(),
	})
	if err := err; err != nil {
		t.Fatalf("NoError: %v", err)
	}
	if srv == nil {
		t.Fatalf("NotNil:  srv")
	}
}

func TestNewServer_InvalidPin(t *testing.T) {
	_, err := NewServer(Config{
		StreamName: "cam1",
		Pin:        "123", // too short
		HKSV:       true,
		Streams:    newMockStreamProvider(),
		Logger:     zerolog.Nop(),
	})
	if err := err; err == nil {
		t.Fatalf("Error: %v", err)
	}
	if !strings.Contains(err.Error(), "invalid pin") {
		t.Fatalf("Contains:  err.Error(), \"invalid pin\"")
	}
}

func TestNewServer_DoorbellCategory(t *testing.T) {
	srv := newTestServer(t, func(c *Config) {
		c.CategoryID = "doorbell"
	})
	if want, got := hap.CategoryDoorbell, srv.MDNSEntry().Info[hap.TXTCategory]; !reflect.DeepEqual(got, want) {
		t.Fatalf("Equal: got %#v, want %#v", got, want)
	}

	// Doorbell accessory should have ProgrammableSwitchEvent char
	char := srv.accessory.GetCharacter("73")
	if char == nil {
		t.Fatalf("NotNil:  char, \"doorbell should have ProgrammableSwitchEvent characteristic\"")
	}
}

func TestNewServer_CameraCategory(t *testing.T) {
	srv := newTestServer(t)
	if want, got := hap.CategoryCamera, srv.MDNSEntry().Info[hap.TXTCategory]; !reflect.DeepEqual(got, want) {
		t.Fatalf("Equal: got %#v, want %#v", got, want)
	}
}

func TestNewServer_ProxyMode(t *testing.T) {
	srv, err := NewServer(Config{
		StreamName: "cam1",
		Pin:        "27041991",
		ProxyURL:   "http://192.168.1.100:51827",
		Streams:    newMockStreamProvider(),
		Logger:     zerolog.Nop(),
	})
	if err := err; err != nil {
		t.Fatalf("NoError: %v", err)
	}
	if srv.Accessory() != nil {
		t.Fatalf("Nil:  srv.Accessory(), \"proxy mode should not create local accessory\"")
	}
	if want, got := "http://192.168.1.100:51827", srv.proxyURL; !reflect.DeepEqual(got, want) {
		t.Fatalf("Equal: got %#v, want %#v", got, want)
	}
}

func TestNewServer_SpeakerDisabledByDefault(t *testing.T) {
	srv := newTestServer(t)
	// Speaker service type is "113"
	svc := srv.accessory.GetService("113")
	if svc != nil {
		t.Fatalf("Nil:  svc, \"speaker service should be removed by default\"")
	}
}

func TestNewServer_SpeakerEnabled(t *testing.T) {
	speakerOn := true
	srv := newTestServer(t, func(c *Config) {
		c.Speaker = &speakerOn
	})
	svc := srv.accessory.GetService("113")
	if svc == nil {
		t.Fatalf("NotNil:  svc, \"speaker service should be present when enabled\"")
	}
}

func TestNewServer_CustomName(t *testing.T) {
	srv := newTestServer(t, func(c *Config) {
		c.Name = "Living Room Camera"
	})
	if want, got := "Living Room Camera", srv.MDNSEntry().Name; !reflect.DeepEqual(got, want) {
		t.Fatalf("Equal: got %#v, want %#v", got, want)
	}
}

func TestNewServer_CustomDeviceID(t *testing.T) {
	srv := newTestServer(t, func(c *Config) {
		c.DeviceID = "AA:BB:CC:DD:EE:FF"
	})
	if want, got := "AA:BB:CC:DD:EE:FF", srv.MDNSEntry().Info[hap.TXTDeviceID]; !reflect.DeepEqual(got, want) {
		t.Fatalf("Equal: got %#v, want %#v", got, want)
	}
}

func TestNewServer_MotionThresholdDefault(t *testing.T) {
	srv := newTestServer(t, func(c *Config) {
		c.MotionMode = "detect"
	})
	if want, got := defaultThreshold, srv.motionThreshold; !reflect.DeepEqual(got, want) {
		t.Fatalf("Equal: got %#v, want %#v", got, want)
	}
}

func TestNewServer_MotionThresholdCustom(t *testing.T) {
	srv := newTestServer(t, func(c *Config) {
		c.MotionMode = "detect"
		c.MotionThreshold = 3.5
	})
	if want, got := 3.5, srv.motionThreshold; !reflect.DeepEqual(got, want) {
		t.Fatalf("Equal: got %#v, want %#v", got, want)
	}
}

func TestNewServer_NonHKSV(t *testing.T) {
	srv, err := NewServer(Config{
		StreamName: "cam1",
		Pin:        "27041991",
		HKSV:       false,
		Streams:    newMockStreamProvider(),
		Logger:     zerolog.Nop(),
	})
	if err := err; err != nil {
		t.Fatalf("NoError: %v", err)
	}
	if srv.Accessory() == nil {
		t.Fatalf("NotNil:  srv.Accessory()")
	}
	// Non-HKSV accessory should NOT have motion sensor
	char := srv.accessory.GetCharacter("22")
	if char != nil {
		t.Fatalf("Nil:  char, \"non-HKSV should not have MotionDetected\"")
	}
}

// ====================================================================
// Pairing Management
// ====================================================================

func TestPairing_AddAndGet(t *testing.T) {
	srv := newTestServer(t)

	pub := []byte{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16,
		17, 18, 19, 20, 21, 22, 23, 24, 25, 26, 27, 28, 29, 30, 31, 32}
	srv.AddPair("client-1", pub, hap.PermissionAdmin)

	got := srv.GetPair("client-1")
	if want, got := pub, got; !reflect.DeepEqual(got, want) {
		t.Fatalf("Equal: got %#v, want %#v", got, want)
	}
}

func TestPairing_GetUnknown(t *testing.T) {
	srv := newTestServer(t)
	if srv.GetPair("nonexistent") != nil {
		t.Fatalf("Nil:  srv.GetPair(\"nonexistent\")")
	}
}

func TestPairing_Delete(t *testing.T) {
	srv := newTestServer(t)
	pub := []byte{1, 2, 3, 4}
	srv.AddPair("client-1", pub, hap.PermissionAdmin)
	if srv.GetPair("client-1") == nil {
		t.Fatalf("NotNil:  srv.GetPair(\"client-1\")")
	}

	srv.DelPair("client-1")
	if srv.GetPair("client-1") != nil {
		t.Fatalf("Nil:  srv.GetPair(\"client-1\")")
	}
}

func TestPairing_DeleteNonexistent(t *testing.T) {
	srv := newTestServer(t)
	// Should not panic
	srv.DelPair("nonexistent")
}

func TestPairing_NoDuplicates(t *testing.T) {
	srv := newTestServer(t)
	pub := []byte{1, 2, 3, 4}
	srv.AddPair("client-1", pub, hap.PermissionAdmin)
	srv.AddPair("client-1", pub, hap.PermissionAdmin) // duplicate
	if want, got := 1, len(srv.pairings); got != want {
		t.Fatalf("Len: got %#v, want %#v", got, want)
	}
}

func TestPairing_MultiplePairs(t *testing.T) {
	srv := newTestServer(t)
	srv.AddPair("client-1", []byte{1}, hap.PermissionAdmin)
	srv.AddPair("client-2", []byte{2}, hap.PermissionAdmin)
	srv.AddPair("client-3", []byte{3}, hap.PermissionAdmin)

	if want, got := 3, len(srv.pairings); got != want {
		t.Fatalf("Len: got %#v, want %#v", got, want)
	}
	if srv.GetPair("client-1") == nil {
		t.Fatalf("NotNil:  srv.GetPair(\"client-1\")")
	}
	if srv.GetPair("client-2") == nil {
		t.Fatalf("NotNil:  srv.GetPair(\"client-2\")")
	}
	if srv.GetPair("client-3") == nil {
		t.Fatalf("NotNil:  srv.GetPair(\"client-3\")")
	}

	srv.DelPair("client-2")
	if want, got := 2, len(srv.pairings); got != want {
		t.Fatalf("Len: got %#v, want %#v", got, want)
	}
	if srv.GetPair("client-2") != nil {
		t.Fatalf("Nil:  srv.GetPair(\"client-2\")")
	}
	if srv.GetPair("client-1") == nil {
		t.Fatalf("NotNil:  srv.GetPair(\"client-1\")")
	}
	if srv.GetPair("client-3") == nil {
		t.Fatalf("NotNil:  srv.GetPair(\"client-3\")")
	}
}

func TestPairing_Persistence(t *testing.T) {
	store := newMockPairingStore()
	srv := newTestServer(t, func(c *Config) {
		c.Store = store
	})

	srv.AddPair("client-1", []byte{1, 2, 3, 4}, hap.PermissionAdmin)

	saved := store.get("test-camera")
	if want, got := 1, len(saved); got != want {
		t.Fatalf("Len: got %#v, want %#v", got, want)
	}
	if !strings.Contains(saved[0], "client_id=client-1") {
		t.Fatalf("Contains:  saved[0], \"client_id=client-1\"")
	}

	srv.DelPair("client-1")
	saved = store.get("test-camera")
	if want, got := 0, len(saved); got != want {
		t.Fatalf("Len: got %#v, want %#v", got, want)
	}
}

func TestPairing_PersistenceError(t *testing.T) {
	store := newMockPairingStore()
	store.err = errors.New("disk full")
	srv := newTestServer(t, func(c *Config) {
		c.Store = store
	})

	// Should not panic, just log the error
	srv.AddPair("client-1", []byte{1}, hap.PermissionAdmin)
	if want, got := 1, len(srv.pairings); got != want {
		t.Fatalf("Len: got %#v, want %#v", got, want)
	} // pairing is still added in memory
}

func TestPairing_PreExisting(t *testing.T) {
	srv, err := NewServer(Config{
		StreamName: "cam1",
		Pin:        "27041991",
		HKSV:       true,
		Pairings:   []string{"client_id=pre-existing&client_public=0102&permissions=1"},
		Streams:    newMockStreamProvider(),
		Logger:     zerolog.Nop(),
	})
	if err := err; err != nil {
		t.Fatalf("NoError: %v", err)
	}

	got := srv.GetPair("pre-existing")
	if want, got := []byte{1, 2}, got; !reflect.DeepEqual(got, want) {
		t.Fatalf("Equal: got %#v, want %#v", got, want)
	}
}

// ====================================================================
// UpdateStatus
// ====================================================================

func TestUpdateStatus_NotPaired(t *testing.T) {
	srv := newTestServer(t)
	if want, got := hap.StatusNotPaired, srv.MDNSEntry().Info[hap.TXTStatusFlags]; !reflect.DeepEqual(got, want) {
		t.Fatalf("Equal: got %#v, want %#v", got, want)
	}
}

func TestUpdateStatus_Paired(t *testing.T) {
	srv := newTestServer(t)
	srv.AddPair("client-1", []byte{1}, hap.PermissionAdmin)
	if want, got := hap.StatusPaired, srv.MDNSEntry().Info[hap.TXTStatusFlags]; !reflect.DeepEqual(got, want) {
		t.Fatalf("Equal: got %#v, want %#v", got, want)
	}
}

func TestUpdateStatus_UnpairedAfterDelete(t *testing.T) {
	srv := newTestServer(t)
	srv.AddPair("client-1", []byte{1}, hap.PermissionAdmin)
	if want, got := hap.StatusPaired, srv.MDNSEntry().Info[hap.TXTStatusFlags]; !reflect.DeepEqual(got, want) {
		t.Fatalf("Equal: got %#v, want %#v", got, want)
	}

	srv.DelPair("client-1")
	if want, got := hap.StatusNotPaired, srv.MDNSEntry().Info[hap.TXTStatusFlags]; !reflect.DeepEqual(got, want) {
		t.Fatalf("Equal: got %#v, want %#v", got, want)
	}
}

// ====================================================================
// Connection Tracking
// ====================================================================

func TestConnTracking_AddDel(t *testing.T) {
	srv := newTestServer(t)
	if len(srv.conns) != 0 {
		t.Fatalf("Empty:  srv.conns")
	}

	conn1 := "conn1"
	conn2 := "conn2"
	srv.AddConn(conn1)
	srv.AddConn(conn2)
	if want, got := 2, len(srv.conns); got != want {
		t.Fatalf("Len: got %#v, want %#v", got, want)
	}

	srv.DelConn(conn1)
	if want, got := 1, len(srv.conns); got != want {
		t.Fatalf("Len: got %#v, want %#v", got, want)
	}

	srv.DelConn(conn2)
	if len(srv.conns) != 0 {
		t.Fatalf("Empty:  srv.conns")
	}
}

func TestConnTracking_DelNonexistent(t *testing.T) {
	srv := newTestServer(t)
	// Should not panic
	srv.DelConn("never-added")
	if len(srv.conns) != 0 {
		t.Fatalf("Empty:  srv.conns")
	}
}

func TestConnTracking_Concurrent(t *testing.T) {
	srv := newTestServer(t)
	var wg sync.WaitGroup

	for i := 0; i < 50; i++ {
		wg.Add(1)
		go func(n int) {
			defer wg.Done()
			conn := fmt.Sprintf("conn-%d", n)
			srv.AddConn(conn)
			time.Sleep(time.Millisecond)
			srv.DelConn(conn)
		}(i)
	}
	wg.Wait()
	if len(srv.conns) != 0 {
		t.Fatalf("Empty:  srv.conns")
	}
}

// ====================================================================
// MarshalJSON
// ====================================================================

func TestMarshalJSON_Unpaired(t *testing.T) {
	srv := newTestServer(t, func(c *Config) {
		c.Name = "TestCam"
	})

	data, err := srv.MarshalJSON()
	if err := err; err != nil {
		t.Fatalf("NoError: %v", err)
	}

	var v map[string]any
	if err := json.Unmarshal(data, &v); err != nil {
		t.Fatalf("NoError: %v", err)
	}

	if want, got := "TestCam", v["name"]; !reflect.DeepEqual(got, want) {
		t.Fatalf("Equal: got %#v, want %#v", got, want)
	}
	if value, _ := v["device_id"].(string); value == "" {
		t.Fatalf("NotEmpty:  v[\"device_id\"]")
	}
	if value, _ := v["setup_code"].(string); value == "" {
		t.Fatalf("NotEmpty:  v[\"setup_code\"]")
	}
	if value, _ := v["setup_id"].(string); value == "" {
		t.Fatalf("NotEmpty:  v[\"setup_id\"]")
	}
	_, hasPaired := v["paired"]
	if hasPaired {
		t.Fatalf("False:  hasPaired, \"paired=0 should be omitted with omitempty\"")
	}
}

func TestMarshalJSON_Paired(t *testing.T) {
	srv := newTestServer(t)
	srv.AddPair("client-1", []byte{1}, hap.PermissionAdmin)

	data, err := srv.MarshalJSON()
	if err := err; err != nil {
		t.Fatalf("NoError: %v", err)
	}

	var v map[string]any
	if err := json.Unmarshal(data, &v); err != nil {
		t.Fatalf("NoError: %v", err)
	}

	if want, got := float64(1), v["paired"]; !reflect.DeepEqual(got, want) {
		t.Fatalf("Equal: got %#v, want %#v", got, want)
	}
	// Setup code should be hidden when paired
	_, hasSetupCode := v["setup_code"]
	if hasSetupCode || v["setup_code"] == "" {
		t.Fatalf("False:  hasSetupCode || v[\"setup_code\"] == \"\", \"setup code should not be in paired JSON\"")
	}
}

// ====================================================================
// GetAccessories
// ====================================================================

func TestGetAccessories(t *testing.T) {
	srv := newTestServer(t)
	accs := srv.GetAccessories(nil)
	if want, got := 1, len(accs); got != want {
		t.Fatalf("Len: got %#v, want %#v", got, want)
	}
	if want, got := srv.accessory, accs[0]; !reflect.DeepEqual(got, want) {
		t.Fatalf("Equal: got %#v, want %#v", got, want)
	}
}

// ====================================================================
// SetMotionDetected
// ====================================================================

func TestSetMotionDetected(t *testing.T) {
	srv := newTestServer(t)

	char := srv.accessory.GetCharacter("22") // MotionDetected
	if char == nil {
		t.Fatalf("NotNil:  char")
	}

	srv.SetMotionDetected(true)
	if want, got := true, char.Value; !reflect.DeepEqual(got, want) {
		t.Fatalf("Equal: got %#v, want %#v", got, want)
	}

	srv.SetMotionDetected(false)
	if want, got := false, char.Value; !reflect.DeepEqual(got, want) {
		t.Fatalf("Equal: got %#v, want %#v", got, want)
	}
}

func TestSetMotionDetected_NoAccessory(t *testing.T) {
	srv := newTestServer(t)
	srv.accessory = nil
	// Should not panic
	srv.SetMotionDetected(true)
}

// ====================================================================
// TriggerDoorbell
// ====================================================================

func TestTriggerDoorbell(t *testing.T) {
	srv := newTestServer(t, func(c *Config) {
		c.CategoryID = "doorbell"
	})

	char := srv.accessory.GetCharacter("73") // ProgrammableSwitchEvent
	if char == nil {
		t.Fatalf("NotNil:  char")
	}

	srv.TriggerDoorbell()
	if want, got := 0, char.Value; !reflect.DeepEqual(got, want) {
		t.Fatalf("Equal: got %#v, want %#v", got, want)
	} // SINGLE_PRESS
}

func TestTriggerDoorbell_CameraAccessory(t *testing.T) {
	srv := newTestServer(t) // camera, not doorbell
	// Should not panic (GetCharacter returns nil, function returns early)
	srv.TriggerDoorbell()
}

// ====================================================================
// GetImage (snapshots)
// ====================================================================

func TestGetImage_NoProvider(t *testing.T) {
	srv := newTestServer(t)
	result := srv.GetImage(nil, 640, 480)
	if result != nil {
		t.Fatalf("Nil:  result")
	}
}

func TestGetImage_WithProvider(t *testing.T) {
	snapshot := &mockSnapshotProvider{data: []byte("fake-jpeg-data")}
	srv := newTestServer(t, func(c *Config) {
		c.Snapshots = snapshot
	})

	result := srv.GetImage(nil, 1920, 1080)
	if want, got := []byte("fake-jpeg-data"), result; !reflect.DeepEqual(got, want) {
		t.Fatalf("Equal: got %#v, want %#v", got, want)
	}
	if !(snapshot.called) {
		t.Fatalf("True:  snapshot.called")
	}
	if want, got := 1920, snapshot.width; !reflect.DeepEqual(got, want) {
		t.Fatalf("Equal: got %#v, want %#v", got, want)
	}
	if want, got := 1080, snapshot.height; !reflect.DeepEqual(got, want) {
		t.Fatalf("Equal: got %#v, want %#v", got, want)
	}
}

func TestGetImage_ProviderError(t *testing.T) {
	snapshot := &mockSnapshotProvider{err: errors.New("no camera")}
	srv := newTestServer(t, func(c *Config) {
		c.Snapshots = snapshot
	})

	result := srv.GetImage(nil, 640, 480)
	if result != nil {
		t.Fatalf("Nil:  result")
	}
}

// ====================================================================
// GetCharacteristic / SetCharacteristic
// ====================================================================

func TestGetCharacteristic_KnownChar(t *testing.T) {
	srv := newTestServer(t)

	// MotionDetected (type "22") should be accessible
	char := srv.accessory.GetCharacter("22")
	if char == nil {
		t.Fatalf("NotNil:  char")
	}

	val := srv.GetCharacteristic(nil, 1, char.IID)
	if want, got := char.Value, val; !reflect.DeepEqual(got, want) {
		t.Fatalf("Equal: got %#v, want %#v", got, want)
	}
}

func TestGetCharacteristic_UnknownIID(t *testing.T) {
	srv := newTestServer(t)
	val := srv.GetCharacteristic(nil, 1, 0xFFFFFF)
	if val != nil {
		t.Fatalf("Nil:  val")
	}
}

func TestGetCharacteristic_SetupEndpoints_NoLiveStream(t *testing.T) {
	srv := newTestServer(t)

	char := srv.accessory.GetCharacter(camera.TypeSetupEndpoints)
	if char == nil {
		t.Fatalf("NotNil:  char")
	}

	val := srv.GetCharacteristic(nil, 1, char.IID)
	if val != nil {
		t.Fatalf("Nil:  val")
	}
}

func TestGetCharacteristic_SetupEndpoints_WithLiveStream(t *testing.T) {
	handler := &mockLiveStreamHandler{endpointsVal: "test-endpoints"}
	srv := newTestServer(t, func(c *Config) {
		c.LiveStream = handler
	})

	char := srv.accessory.GetCharacter(camera.TypeSetupEndpoints)
	val := srv.GetCharacteristic(nil, 1, char.IID)
	if want, got := "test-endpoints", val; !reflect.DeepEqual(got, want) {
		t.Fatalf("Equal: got %#v, want %#v", got, want)
	}
}

func TestSetCharacteristic_GenericChar(t *testing.T) {
	srv := newTestServer(t)

	// Active (type "B0") — generic set
	char := srv.accessory.GetCharacter("B0")
	if char == nil {
		t.Fatalf("NotNil:  char")
	}

	srv.SetCharacteristic(nil, 1, char.IID, 0)
	if want, got := 0, char.Value; !reflect.DeepEqual(got, want) {
		t.Fatalf("Equal: got %#v, want %#v", got, want)
	}
}

func TestSetCharacteristic_PersistsAudioToggle(t *testing.T) {
	store := newMockPairingStore()
	srv := newTestServer(t, func(c *Config) { c.Store = store })

	// RecordingAudioActive ("226") is FormatUInt8: HAP delivers it as a JSON
	// number, decoded to float64 - not bool - so this must be handled as
	// such, or the persisted value silently never gets set.
	char := srv.accessory.GetCharacter("226")
	if char == nil {
		t.Fatalf("NotNil:  char")
	}

	srv.SetCharacteristic(nil, 1, char.IID, float64(1))
	if want, got := float64(1), char.Value; !reflect.DeepEqual(got, want) {
		t.Fatalf("Equal: got %#v, want %#v", got, want)
	}

	v, ok := store.getChar("test-camera", "226")
	if !(ok) {
		t.Fatalf("True:  ok, \"value should have been persisted\"")
	}
	if !(v) {
		t.Fatalf("True:  v")
	}

	srv.SetCharacteristic(nil, 1, char.IID, float64(0))
	v, ok = store.getChar("test-camera", "226")
	if !(ok) {
		t.Fatalf("True:  ok")
	}
	if v {
		t.Fatalf("False:  v")
	}
}

func TestSetCharacteristic_PersistsOperatingModeToggle(t *testing.T) {
	store := newMockPairingStore()
	srv := newTestServer(t, func(c *Config) { c.Store = store })

	// HomeKitCameraActive ("21B") is FormatBool: HAP delivers it as a JSON
	// bool directly.
	char := srv.accessory.GetCharacter("21B")
	if char == nil {
		t.Fatalf("NotNil:  char")
	}

	srv.SetCharacteristic(nil, 1, char.IID, false)

	v, ok := store.getChar("test-camera", "21B")
	if !(ok) {
		t.Fatalf("True:  ok")
	}
	if v {
		t.Fatalf("False:  v")
	}
}

func TestNewServer_LoadsPersistedOperatingState(t *testing.T) {
	recAudio := true
	camActive := false
	srv := newTestServer(t, func(c *Config) {
		c.RecordingAudioActive = &recAudio
		c.HomeKitCameraActive = &camActive
	})

	char226 := srv.accessory.GetCharacter("226")
	if char226 == nil {
		t.Fatalf("NotNil:  char226")
	}
	if want, got := fmt.Sprint(1), fmt.Sprint(char226.Value); got != want {
		t.Fatalf("EqualValues: got %#v, want %#v (%v)", got, want, "persisted true should override the hardcoded default of off")
	}

	char21B := srv.accessory.GetCharacter("21B")
	if char21B == nil {
		t.Fatalf("NotNil:  char21B")
	}
	if want, got := false, char21B.Value; !reflect.DeepEqual(got, want) {
		t.Fatalf("Equal: got %#v, want %#v (%v)", got, want, "persisted false should override the hardcoded default of on")
	}

	// Untouched toggle keeps the spec default (on).
	char223 := srv.accessory.GetCharacter("223")
	if char223 == nil {
		t.Fatalf("NotNil:  char223")
	}
	if want, got := true, char223.Value; !reflect.DeepEqual(got, want) {
		t.Fatalf("Equal: got %#v, want %#v", got, want)
	}
}

func TestSetCharacteristic_UnknownIID(t *testing.T) {
	srv := newTestServer(t)
	// Should not panic
	srv.SetCharacteristic(nil, 1, 0xFFFFFF, "value")
}

func TestSetCharacteristic_SetupEndpoints_WithLiveStream(t *testing.T) {
	handler := &mockLiveStreamHandler{}
	srv := newTestServer(t, func(c *Config) {
		c.LiveStream = handler
	})

	char := srv.accessory.GetCharacter(camera.TypeSetupEndpoints)
	if char == nil {
		t.Fatalf("NotNil:  char")
	}

	// Create valid TLV8 base64 data for SetupEndpointsRequest
	req := camera.SetupEndpointsRequest{
		SessionID: "test-session-id-1234",
	}
	encoded, err := tlv8.MarshalBase64(req)
	if err := err; err != nil {
		t.Fatalf("NoError: %v", err)
	}

	srv.SetCharacteristic(nil, 1, char.IID, encoded)
	if !(handler.setupCalled) {
		t.Fatalf("True:  handler.setupCalled")
	}
}

func TestSetCharacteristic_SetupEndpoints_NoLiveStream(t *testing.T) {
	srv := newTestServer(t) // no live stream handler

	char := srv.accessory.GetCharacter(camera.TypeSetupEndpoints)
	if char == nil {
		t.Fatalf("NotNil:  char")
	}

	req := camera.SetupEndpointsRequest{SessionID: "test"}
	encoded, _ := tlv8.MarshalBase64(req)

	// Should not panic
	srv.SetCharacteristic(nil, 1, char.IID, encoded)
}

func TestSetCharacteristic_SetupEndpoints_InvalidTLV8(t *testing.T) {
	handler := &mockLiveStreamHandler{}
	srv := newTestServer(t, func(c *Config) {
		c.LiveStream = handler
	})

	char := srv.accessory.GetCharacter(camera.TypeSetupEndpoints)
	srv.SetCharacteristic(nil, 1, char.IID, "not-valid-base64-tlv8")
	if handler.setupCalled {
		t.Fatalf("False:  handler.setupCalled, \"invalid TLV8 should not call handler\"")
	}
}

func TestSetCharacteristic_SelectedStream_Start(t *testing.T) {
	handler := &mockLiveStreamHandler{}
	srv := newTestServer(t, func(c *Config) {
		c.LiveStream = handler
	})

	char := srv.accessory.GetCharacter(camera.TypeSelectedStreamConfiguration)
	if char == nil {
		t.Fatalf("NotNil:  char")
	}

	conf := camera.SelectedStreamConfiguration{
		Control: camera.SessionControl{
			SessionID: "session-123",
			Command:   camera.SessionCommandStart,
		},
	}
	encoded, err := tlv8.MarshalBase64(conf)
	if err := err; err != nil {
		t.Fatalf("NoError: %v", err)
	}

	srv.SetCharacteristic(nil, 1, char.IID, encoded)
	if !(handler.startCalled) {
		t.Fatalf("True:  handler.startCalled")
	}
}

func TestSetCharacteristic_SelectedStream_End(t *testing.T) {
	handler := &mockLiveStreamHandler{}
	srv := newTestServer(t, func(c *Config) {
		c.LiveStream = handler
	})

	char := srv.accessory.GetCharacter(camera.TypeSelectedStreamConfiguration)
	conf := camera.SelectedStreamConfiguration{
		Control: camera.SessionControl{
			SessionID: "session-123",
			Command:   camera.SessionCommandEnd,
		},
	}
	encoded, _ := tlv8.MarshalBase64(conf)

	srv.SetCharacteristic(nil, 1, char.IID, encoded)
	if !(handler.stopCalled) {
		t.Fatalf("True:  handler.stopCalled")
	}
}

func TestSetCharacteristic_SelectedStream_NoLiveStream(t *testing.T) {
	srv := newTestServer(t)

	char := srv.accessory.GetCharacter(camera.TypeSelectedStreamConfiguration)
	conf := camera.SelectedStreamConfiguration{
		Control: camera.SessionControl{Command: camera.SessionCommandStart},
	}
	encoded, _ := tlv8.MarshalBase64(conf)

	// Should not panic
	srv.SetCharacteristic(nil, 1, char.IID, encoded)
}

func TestSetCharacteristic_SelectedRecordingConfig(t *testing.T) {
	streams := newMockStreamProvider()
	srv := newTestServer(t, func(c *Config) {
		c.MotionMode = "detect"
		c.Streams = streams
	})

	char := srv.accessory.GetCharacter(camera.TypeSelectedCameraRecordingConfiguration)
	if char == nil {
		t.Fatalf("NotNil:  char")
	}

	srv.SetCharacteristic(nil, 1, char.IID, "some-config-value")
	if want, got := "some-config-value", char.Value; !reflect.DeepEqual(got, want) {
		t.Fatalf("Equal: got %#v, want %#v", got, want)
	}
}

func TestSetCharacteristic_DataStreamTransport_CloseRequest(t *testing.T) {
	srv := newTestServer(t)

	char := srv.accessory.GetCharacter(camera.TypeSetupDataStreamTransport)
	if char == nil {
		t.Fatalf("NotNil:  char")
	}

	// Create a close request (SessionCommandType != 0)
	req := camera.SetupDataStreamTransportRequest{
		SessionCommandType: 1, // close
	}
	encoded, err := tlv8.MarshalBase64(req)
	if err := err; err != nil {
		t.Fatalf("NoError: %v", err)
	}

	// Should not panic (no active session)
	srv.SetCharacteristic(nil, 1, char.IID, encoded)
}

func TestSetCharacteristic_DataStreamTransport_InvalidTLV8(t *testing.T) {
	srv := newTestServer(t)

	char := srv.accessory.GetCharacter(camera.TypeSetupDataStreamTransport)
	// Invalid TLV8 — should log error and return
	srv.SetCharacteristic(nil, 1, char.IID, "bad-data")
}

// ====================================================================
// prepareHKSVConsumer / takePreparedConsumer
// ====================================================================

func TestTakePreparedConsumer_None(t *testing.T) {
	srv := newTestServer(t)
	if srv.takePreparedConsumer() != nil {
		t.Fatalf("Nil:  srv.takePreparedConsumer()")
	}
}

func TestTakePreparedConsumer_Available(t *testing.T) {
	srv := newTestServer(t)
	consumer := NewHKSVConsumer(zerolog.Nop(), "test")
	srv.preparedConsumer = consumer

	got := srv.takePreparedConsumer()
	if want, got := consumer, got; !reflect.DeepEqual(got, want) {
		t.Fatalf("Equal: got %#v, want %#v", got, want)
	}
	if srv.preparedConsumer != nil {
		t.Fatalf("Nil:  srv.preparedConsumer, \"should be cleared after take\"")
	}
}

func TestTakePreparedConsumer_OnlyOnce(t *testing.T) {
	srv := newTestServer(t)
	srv.preparedConsumer = NewHKSVConsumer(zerolog.Nop(), "test")

	first := srv.takePreparedConsumer()
	if first == nil {
		t.Fatalf("NotNil:  first")
	}

	second := srv.takePreparedConsumer()
	if second != nil {
		t.Fatalf("Nil:  second, \"second take should return nil\"")
	}
}

// ====================================================================
// startMotionDetector
// ====================================================================

func TestStartMotionDetector_AddsAndRemoves(t *testing.T) {
	streams := newMockStreamProvider()
	srv := newTestServer(t, func(c *Config) {
		c.MotionMode = "detect"
		c.Streams = streams
	})

	done := make(chan struct{})
	go func() {
		defer close(done)
		srv.startMotionDetector()
	}()

	// Wait for consumer to be added
	if !waitForCondition(func() bool {
		return streams.count("test-camera") == 1
	}, 2*time.Second, 10*time.Millisecond) {
		t.Fatal("condition did not become true before the deadline")
	}

	// Motion detector should be set
	srv.mu.Lock()
	det := srv.motionDetector
	srv.mu.Unlock()
	if det == nil {
		t.Fatalf("NotNil:  det")
	}

	// Stop the detector
	_ = det.Stop()
	<-done

	// Should be cleaned up
	if want, got := 0, streams.count("test-camera"); !reflect.DeepEqual(got, want) {
		t.Fatalf("Equal: got %#v, want %#v", got, want)
	}
	srv.mu.Lock()
	if srv.motionDetector != nil {
		t.Fatalf("Nil:  srv.motionDetector")
	}
	srv.mu.Unlock()
}

func TestStartMotionDetector_Idempotent(t *testing.T) {
	streams := newMockStreamProvider()
	srv := newTestServer(t, func(c *Config) {
		c.MotionMode = "detect"
		c.Streams = streams
	})

	// Start first detector
	done1 := make(chan struct{})
	go func() {
		defer close(done1)
		srv.startMotionDetector()
	}()

	if !waitForCondition(func() bool {
		return streams.count("test-camera") == 1
	}, 2*time.Second, 10*time.Millisecond) {
		t.Fatal("condition did not become true before the deadline")
	}

	// Second start should be no-op
	done2 := make(chan struct{})
	go func() {
		defer close(done2)
		srv.startMotionDetector()
	}()
	<-done2 // returns immediately

	// Should still have only 1 consumer
	if want, got := 1, streams.count("test-camera"); !reflect.DeepEqual(got, want) {
		t.Fatalf("Equal: got %#v, want %#v", got, want)
	}

	srv.stopMotionDetector()
	<-done1
}

func TestStartMotionDetector_StreamError(t *testing.T) {
	streams := newMockStreamProvider()
	streams.addErr = errors.New("stream not found")
	srv := newTestServer(t, func(c *Config) {
		c.MotionMode = "detect"
		c.Streams = streams
	})

	srv.startMotionDetector()

	// Should clean up and not leave a dangling detector
	srv.mu.Lock()
	if srv.motionDetector != nil {
		t.Fatalf("Nil:  srv.motionDetector")
	}
	srv.mu.Unlock()
}

// ====================================================================
// isClosedConnErr
// ====================================================================

func TestIsClosedConnErr(t *testing.T) {
	if isClosedConnErr(nil) {
		t.Fatalf("False:  isClosedConnErr(nil)")
	}
	if isClosedConnErr(errors.New("something")) {
		t.Fatalf("False:  isClosedConnErr(errors.New(\"something\"))")
	}
	if !(isClosedConnErr(errors.New("use of closed network connection"))) {
		t.Fatalf("True:  isClosedConnErr(errors.New(\"use of closed network connection\"))")
	}
	if !(isClosedConnErr(fmt.Errorf("wrapped: %w",
		errors.New("read: use of closed network connection")))) {
		t.Fatalf("True:  isClosedConnErr(fmt.Errorf(\"wrapped: %%w\",\r\n\t\terrors.New(\"read: use of closed network connection\")))")
	}
}

// ====================================================================
// Consumer Integration: realistic fMP4 flow via AddTrack
// ====================================================================

func TestConsumer_AddTrack_H264(t *testing.T) {
	c := NewHKSVConsumer(zerolog.Nop(), "test")

	videoMedia := c.Medias[0]
	videoCodec := &core.Codec{
		Name:      core.CodecH264,
		ClockRate: 90000,
		FmtpLine:  testRecordingFmtp,
	}
	receiver := core.NewReceiver(videoMedia, videoCodec)

	err := c.AddTrack(videoMedia, videoCodec, receiver)
	if err := err; err != nil {
		t.Fatalf("NoError: %v", err)
	}
	if want, got := 1, len(c.Senders); got != want {
		t.Fatalf("Len: got %#v, want %#v", got, want)
	}
}

func TestConsumer_AddTrack_H264AndAAC(t *testing.T) {
	c := NewHKSVConsumer(zerolog.Nop(), "test")

	videoCodec := &core.Codec{
		Name:      core.CodecH264,
		ClockRate: 90000,
		FmtpLine:  testRecordingFmtp,
	}
	audioCodec := &core.Codec{
		Name:      core.CodecAAC,
		ClockRate: 16000,
		Channels:  1,
	}

	vReceiver := core.NewReceiver(c.Medias[0], videoCodec)
	aReceiver := core.NewReceiver(c.Medias[1], audioCodec)

	err := c.AddTrack(c.Medias[0], videoCodec, vReceiver)
	if err := err; err != nil {
		t.Fatalf("NoError: %v", err)
	}

	err = c.AddTrack(c.Medias[1], audioCodec, aReceiver)
	if err := err; err != nil {
		t.Fatalf("NoError: %v", err)
	}

	if want, got := 2, len(c.Senders); got != want {
		t.Fatalf("Len: got %#v, want %#v", got, want)
	}

	// Init should be built after both tracks added
	select {
	case <-c.initDone:
		if err := c.initErr; err != nil {
			t.Fatalf("NoError: %v", err)
		}
		if len(c.initData) == 0 {
			t.Fatalf("NotEmpty:  c.initData")
		}
	default:
		t.Fatal("initDone should be closed after both tracks are added")
	}
}

func TestConsumer_AddTrack_UnsupportedCodec(t *testing.T) {
	c := NewHKSVConsumer(zerolog.Nop(), "test")

	codec := &core.Codec{Name: core.CodecVP9, ClockRate: 90000}
	receiver := core.NewReceiver(c.Medias[0], codec)

	err := c.AddTrack(c.Medias[0], codec, receiver)
	if err := err; err != nil {
		t.Fatalf("NoError: %v", err)
	} // returns nil for unsupported
	if want, got := 0, len(c.Senders); got != want {
		t.Fatalf("Len: got %#v, want %#v (%v)", got, want, "unsupported codec should not add sender")
	}
}

func TestConsumer_AddTrack_LateTrackIgnored(t *testing.T) {
	c := NewHKSVConsumer(zerolog.Nop(), "test")

	// Build init with one track
	videoCodec := &core.Codec{Name: core.CodecH264, ClockRate: 90000, FmtpLine: testRecordingFmtp}
	vReceiver := core.NewReceiver(c.Medias[0], videoCodec)
	_ = c.AddTrack(c.Medias[0], videoCodec, vReceiver)

	audioCodec := &core.Codec{Name: core.CodecAAC, ClockRate: 16000, Channels: 1}
	aReceiver := core.NewReceiver(c.Medias[1], audioCodec)
	_ = c.AddTrack(c.Medias[1], audioCodec, aReceiver)

	// Init is built
	<-c.initDone

	// Late track should be ignored
	lateCodec := &core.Codec{Name: core.CodecH264, ClockRate: 90000}
	lateReceiver := core.NewReceiver(c.Medias[0], lateCodec)
	err := c.AddTrack(c.Medias[0], lateCodec, lateReceiver)
	if err := err; err != nil {
		t.Fatalf("NoError: %v", err)
	}
	if want, got := 2, len(c.Senders); got != want {
		t.Fatalf("Len: got %#v, want %#v (%v)", got, want, "late track should not add another sender")
	}
}

// ====================================================================
// Full HKSV Recording Flow (integration)
// ====================================================================

func TestConsumer_FullRecordingFlow(t *testing.T) {
	// This test simulates a realistic HKSV recording:
	// 1. Create consumer with H264+AAC tracks
	// 2. Activate with HDS session
	// 3. Send keyframe + P-frames as GOP
	// 4. Send next keyframe (triggers flush)
	// 5. Verify fragment received on controller side

	acc, ctrl := newTestSessionPair(t)
	c := NewHKSVConsumer(zerolog.Nop(), "test")

	// Add tracks
	videoCodec := &core.Codec{Name: core.CodecH264, ClockRate: 90000, FmtpLine: testRecordingFmtp}
	audioCodec := &core.Codec{Name: core.CodecAAC, ClockRate: 16000, Channels: 1}
	vReceiver := core.NewReceiver(c.Medias[0], videoCodec)
	aReceiver := core.NewReceiver(c.Medias[1], audioCodec)
	if err := c.AddTrack(c.Medias[0], videoCodec, vReceiver); err != nil {
		t.Fatalf("NoError: %v", err)
	}
	if err := c.AddTrack(c.Medias[1], audioCodec, aReceiver); err != nil {
		t.Fatalf("NoError: %v", err)
	}

	// Read init from controller side
	initDone := make(chan struct{})
	go func() {
		defer close(initDone)
		msg, err := ctrl.ReadMessage()
		if err != nil {
			t.Error(err)
			return
		}
		if want, got := "dataSend", msg.Protocol; !reflect.DeepEqual(got, want) {
			t.Errorf("got %#v, want %#v", got, want)
		}
		packets := msg.Body["packets"].([]any)
		pkt := packets[0].(map[string]any)
		meta := pkt["metadata"].(map[string]any)
		if want, got := "mediaInitialization", meta["dataType"]; !reflect.DeepEqual(got, want) {
			t.Errorf("got %#v, want %#v", got, want)
		}
	}()

	// Activate
	if err := c.Activate(acc, 1); err != nil {
		t.Fatalf("NoError: %v", err)
	}
	<-initDone

	if !(c.active) {
		t.Fatalf("True:  c.active")
	}
	if want, got := 2, c.seqNum; !reflect.DeepEqual(got, want) {
		t.Fatalf("Equal: got %#v, want %#v", got, want)
	}

	// Simulate GOP: keyframe + P-frames
	// Send a fake keyframe (IDR NAL type 5)
	keyframePayload := make([]byte, 2000)
	keyframePayload[4] = 0x65 // NAL type 5 = IDR
	c.mu.Lock()
	b := c.muxer.GetPayload(0, &rtp.Packet{
		Header:  rtp.Header{Timestamp: 0, SequenceNumber: 1},
		Payload: keyframePayload,
	})
	c.fragBuf = append(c.fragBuf, b...)

	// Add some P-frames
	for i := 0; i < 5; i++ {
		pFramePayload := make([]byte, 500)
		pFramePayload[4] = 0x41 // NAL type 1 = non-IDR
		b = c.muxer.GetPayload(0, &rtp.Packet{
			Header:  rtp.Header{Timestamp: uint32(3000 * (i + 1)), SequenceNumber: uint16(i + 2)},
			Payload: pFramePayload,
		})
		c.fragBuf = append(c.fragBuf, b...)
	}
	c.mu.Unlock()

	// Read fragment from controller side
	fragDone := make(chan struct{})
	go func() {
		defer close(fragDone)
		msg, err := ctrl.ReadMessage()
		if err != nil {
			t.Error(err)
			return
		}
		packets := msg.Body["packets"].([]any)
		pkt := packets[0].(map[string]any)
		meta := pkt["metadata"].(map[string]any)
		if want, got := "mediaFragment", meta["dataType"]; !reflect.DeepEqual(got, want) {
			t.Errorf("got %#v, want %#v", got, want)
		}
		if want, got := int64(2), meta["dataSequenceNumber"].(int64); !reflect.DeepEqual(got, want) {
			t.Errorf("got %#v, want %#v", got, want)
		}
	}()

	// Flush the fragment
	c.mu.Lock()
	c.flushFragment()
	c.mu.Unlock()

	<-fragDone
	if !waitForCondition(func() bool {
		c.mu.Lock()
		defer c.mu.Unlock()
		return c.seqNum == 3
	}, time.Second, time.Millisecond) {
		t.Fatal("condition did not become true before the deadline")
	}

	// Stop
	if err := c.Stop(); err != nil {
		t.Fatalf("NoError: %v", err)
	}
	if c.active {
		t.Fatalf("False:  c.active")
	}
}

// ====================================================================
// Motion Detector Integration with Server
// ====================================================================

func TestMotionDetector_IntegrationWithServer(t *testing.T) {
	// Simulates: server starts motion detector, detector triggers motion,
	// server updates MotionDetected characteristic

	streams := newMockStreamProvider()
	srv := newTestServer(t, func(c *Config) {
		c.MotionMode = "detect"
		c.MotionThreshold = 2.0
		c.Streams = streams
	})

	motionChar := srv.accessory.GetCharacter("22")
	if motionChar == nil {
		t.Fatalf("NotNil:  motionChar")
	}

	// Start motion detector in background
	done := make(chan struct{})
	go func() {
		defer close(done)
		srv.startMotionDetector()
	}()

	// Wait for detector to be registered
	if !waitForCondition(func() bool {
		srv.mu.Lock()
		defer srv.mu.Unlock()
		return srv.motionDetector != nil
	}, 2*time.Second, 10*time.Millisecond) {
		t.Fatal("condition did not become true before the deadline")
	}

	// Manually trigger motion through the detector
	srv.mu.Lock()
	det := srv.motionDetector
	srv.mu.Unlock()

	// Feed warmup frames
	for i := 0; i < motionWarmupFrames; i++ {
		det.handlePacket(makePFrame(500))
	}
	det.holdBudget = 10
	det.cooldownBudget = 5

	// Trigger motion with large frame
	det.handlePacket(makePFrame(5000))

	// MotionDetected characteristic should be true
	if want, got := true, motionChar.Value; !reflect.DeepEqual(got, want) {
		t.Fatalf("Equal: got %#v, want %#v", got, want)
	}

	// Expire hold
	for i := 0; i < 10; i++ {
		det.handlePacket(makePFrame(500))
	}

	// MotionDetected should be false
	if want, got := false, motionChar.Value; !reflect.DeepEqual(got, want) {
		t.Fatalf("Equal: got %#v, want %#v", got, want)
	}

	// Clean up
	_ = det.Stop()
	<-done
}

// ====================================================================
// connLabel
// ====================================================================

func TestConnLabel(t *testing.T) {
	if !strings.Contains(connLabel("hello"), "string") {
		t.Fatalf("Contains:  connLabel(\"hello\"), \"string\"")
	}
	if !strings.Contains(connLabel(42), "int") {
		t.Fatalf("Contains:  connLabel(42), \"int\"")
	}
}

// ====================================================================
// connLabel with HDS conn
// ====================================================================

func TestConnLabel_HDSConn(t *testing.T) {
	key := []byte(core.RandString(16, 0))
	salt := core.RandString(32, 0)
	c1, c2 := net.Pipe()
	defer c1.Close()
	defer c2.Close()

	hdsConn, err := hds.NewConn(c1, key, salt, false)
	if err := err; err != nil {
		t.Fatalf("NoError: %v", err)
	}

	label := connLabel(hdsConn)
	if !strings.Contains(label, "hds") {
		t.Fatalf("Contains:  label, \"hds\"")
	}
}

func TestConfigNumber(t *testing.T) {
	plain := camera.NewAccessory("AlexxIT", "go2rtc", "cam", "-", "1.0")
	hksv := camera.NewHKSVAccessory("AlexxIT", "go2rtc", "cam", "-", "1.0", camera.DefaultOperatingState)

	// Stable for an unchanged database: a controller that already re-read
	// /accessories must not be told to do it again on every restart.
	if want, got := configNumber(plain), configNumber(plain); !reflect.DeepEqual(got, want) {
		t.Fatalf("Equal: got %#v, want %#v", got, want)
	}

	// Changed when the database changes, which is the whole point - a paired
	// Home Hub only re-reads /accessories when c# moves.
	if want, got := configNumber(plain), configNumber(hksv); reflect.DeepEqual(got, want) {
		t.Fatalf("NotEqual: got %#v, want %#v", got, want)
	}

	// c# is a uint16 and must be >= 1.
	for _, acc := range []*hap.Accessory{plain, hksv} {
		n, err := strconv.Atoi(configNumber(acc))
		if err := err; err != nil {
			t.Fatalf("NoError: %v", err)
		}
		if got, want := n, 1; got < want {
			t.Fatalf("GreaterOrEqual: got %#v, want %#v", got, want)
		}
		if got, want := n, 65535; got > want {
			t.Fatalf("LessOrEqual: got %#v, want %#v", got, want)
		}
	}
}
