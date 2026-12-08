// Package hksv provides a reusable HomeKit Secure Video server library.
//
// It implements HKSV recording (fMP4 over HDS DataStream), motion detection,
// and integrates with the HAP protocol for HomeKit pairing and communication.
//
// Usage:
//
//	srv, err := hksv.NewServer(hksv.Config{
//	    StreamName: "camera1",
//	    Pin:        "27041991",
//	    HKSV:       true,
//	    MotionMode: "detect",
//	    Streams:    myStreamProvider,
//	    Logger:     logger,
//	    Port:       8080,
//	})
//	// Register srv.Handle as HTTP handler for HAP paths
//	// Advertise srv.MDNSEntry() via mDNS
//
// Author: Sergei "svk" Krashevich <svk@svk.su>
package hksv

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/hap"
	"github.com/AlexxIT/go2rtc/pkg/hap/camera"
	"github.com/AlexxIT/go2rtc/pkg/hap/hds"
	"github.com/AlexxIT/go2rtc/pkg/hap/tlv8"
	"github.com/AlexxIT/go2rtc/pkg/homekit"
	"github.com/AlexxIT/go2rtc/pkg/mdns"
	"github.com/rs/zerolog"
)

// StreamProvider provides access to media streams.
// The host application implements this to connect the HKSV library
// to its own stream management system.
type StreamProvider interface {
	// AddConsumer connects a consumer to the named stream.
	AddConsumer(streamName string, consumer core.Consumer) error
	// RemoveConsumer disconnects a consumer from the named stream.
	RemoveConsumer(streamName string, consumer core.Consumer)
}

// PairingStore persists HAP pairing data and controller-set characteristic
// state that must survive a restart - e.g. Home's per-camera "Record Audio"
// toggle. HAP gives the controller no way to resend its last value, so
// whatever the accessory advertises at boot is what Home displays; without
// this, every restart silently reverts these toggles to their defaults.
type PairingStore interface {
	SavePairings(streamName string, pairings []string) error
	SaveCharacteristic(streamName, charType string, value bool) error
}

// SnapshotProvider generates JPEG snapshots for HomeKit /resource requests.
type SnapshotProvider interface {
	GetSnapshot(streamName string, width, height int) ([]byte, error)
}

// H264SnapshotProvider can reuse a recent keyframe from recording prebuffer.
type H264SnapshotProvider interface {
	GetSnapshotFromH264(streamName string, width, height int, keyframe []byte) ([]byte, error)
}

// LiveStreamHandler handles live-streaming requests (SetupEndpoints, SelectedStreamConfiguration).
// Implementation is external because it depends on SRTP.
type LiveStreamHandler interface {
	// SetupEndpoints handles a SetupEndpoints request (ch118).
	// Returns the response to store as characteristic value.
	SetupEndpoints(conn net.Conn, offer *camera.SetupEndpointsRequest) (any, error)

	// GetEndpointsResponse returns the current endpoints response (for GET requests).
	GetEndpointsResponse() any

	// StartStream starts RTP streaming with the given configuration (ch117 command=start).
	// The connTracker is used to register/unregister the live stream connection.
	StartStream(streamName string, conf *camera.SelectedStreamConfiguration, connTracker ConnTracker) error

	// StopStream stops a stream matching the given session ID.
	StopStream(sessionID string, connTracker ConnTracker) error
}

// ConnTracker allows the live stream handler to track connections on the server.
type ConnTracker interface {
	AddConn(v any)
	DelConn(v any)
}

// Config for creating an HKSV server.
type Config struct {
	StreamName      string
	RecordingStream string
	Pin             string   // HomeKit pairing PIN (e.g., "27041991")
	Name            string   // mDNS display name (auto-generated if empty)
	DeviceID        string   // MAC-like device ID (auto-generated if empty)
	DevicePrivate   string   // ed25519 private key hex (auto-generated if empty)
	CategoryID      string   // "camera" or "doorbell"
	Pairings        []string // pre-existing pairings
	ProxyURL        string   // if set, acts as transparent proxy (no local accessory)
	HKSV            bool
	MotionMode      string // "api", "continuous", "detect"
	// RecordingResolution overrides what the accessory advertises for
	// recording, as "WIDTHxHEIGHT". Needed for cameras whose sensor is not
	// 16:9, which cannot use the default sizes without cropping.
	RecordingResolution string
	Prebuffer           time.Duration

	MotionThreshold float64 // ratio threshold for "detect" mode (default 2.0)
	Speaker         *bool   // include Speaker service for 2-way audio (default false)
	UserAgent       string  // for mDNS TXTModel field
	Version         string  // for accessory firmware version

	// Persisted controller-set toggles, loaded from prior state. nil means
	// "no controller has written this yet" - use the HAP-spec default
	// rather than false, since e.g. HomeKitCameraActive defaults to true.
	RecordingActive         *bool
	RecordingAudioActive    *bool
	HomeKitCameraActive     *bool
	EventSnapshotsActive    *bool
	PeriodicSnapshotsActive *bool

	// Dependencies (injected by host)
	Streams    StreamProvider
	Store      PairingStore      // optional, nil = no persistence
	Snapshots  SnapshotProvider  // optional, nil = no snapshots
	LiveStream LiveStreamHandler // optional, nil = HKSV only (no live streaming)
	Logger     zerolog.Logger

	// Network
	Port     uint16   // HAP HTTP port
	HDSPorts []uint16 // optional pool of listener ports; empty uses an OS-assigned port
}

// Server is a complete HKSV camera server.
type Server struct {
	hap  *hap.Server
	mdns *mdns.ServiceEntry
	log  zerolog.Logger

	pairings []string
	conns    []any
	mu       sync.Mutex

	accessory       *hap.Accessory
	setupID         string
	stream          string // stream name
	recordingStream string
	hdsPorts        []uint16
	motionActive    bool      // guarded by mu
	motionEnded     time.Time // guarded by mu
	snapshotMu      sync.Mutex
	snapshotH264    []byte // immutable Annex B keyframe
	snapshotAt      time.Time

	proxyURL string // transparent proxy URL

	// Injected dependencies
	streams    StreamProvider
	store      PairingStore
	snapshots  SnapshotProvider
	liveStream LiveStreamHandler

	// HKSV fields
	motionMode       string
	motionThreshold  float64
	motionDetector   *MotionDetector
	hksvSession      *hksvSession
	continuousMotion bool
	preparedConsumer *HKSVConsumer
	preparing        bool
	prebuffer        time.Duration
	nativeRecording  bool
	cameraActive     bool
	recordingActive  bool
	recordingAudio   bool
}

// NewServer creates a new HKSV server with the given configuration.
func NewServer(cfg Config) (*Server, error) {
	if slices.Contains(cfg.HDSPorts, uint16(0)) {
		return nil, errors.New("hksv: hds_ports must contain only nonzero TCP ports")
	}
	if cfg.Pin == "" {
		cfg.Pin = "27041991"
	}

	pin, err := hap.SanitizePin(cfg.Pin)
	if err != nil {
		return nil, fmt.Errorf("hksv: invalid pin: %w", err)
	}

	deviceID := CalcDeviceID(cfg.DeviceID, cfg.StreamName)
	name := CalcName(cfg.Name, deviceID)
	setupID := CalcSetupID(cfg.StreamName)

	srv := &Server{
		stream:          cfg.StreamName,
		pairings:        cfg.Pairings,
		setupID:         setupID,
		log:             cfg.Logger,
		streams:         cfg.Streams,
		store:           cfg.Store,
		snapshots:       cfg.Snapshots,
		liveStream:      cfg.LiveStream,
		motionMode:      cfg.MotionMode,
		motionThreshold: cfg.MotionThreshold,
	}

	srv.hap = &hap.Server{
		Pin:             pin,
		DeviceID:        deviceID,
		DevicePrivate:   CalcDevicePrivate(cfg.DevicePrivate, cfg.StreamName),
		GetClientPublic: srv.GetPair,
	}

	categoryID := CalcCategoryID(cfg.CategoryID)

	srv.mdns = &mdns.ServiceEntry{
		Name: name,
		Port: cfg.Port,
		Info: map[string]string{
			hap.TXTConfigNumber: "1",
			hap.TXTFeatureFlags: "0",
			hap.TXTDeviceID:     deviceID,
			hap.TXTModel:        cfg.UserAgent,
			hap.TXTProtoVersion: "1.1",
			hap.TXTStateNumber:  "1",
			hap.TXTStatusFlags:  hap.StatusNotPaired,
			hap.TXTCategory:     categoryID,
			hap.TXTSetupHash:    hap.SetupHash(setupID, deviceID),
		},
	}

	srv.UpdateStatus()
	srv.hdsPorts = slices.Clone(cfg.HDSPorts)
	srv.recordingStream = cfg.RecordingStream
	if srv.recordingStream == "" {
		srv.recordingStream = srv.stream
	}
	srv.recordingActive = cfg.RecordingActive != nil && *cfg.RecordingActive
	srv.recordingAudio = cfg.RecordingAudioActive != nil && *cfg.RecordingAudioActive
	srv.nativeRecording = cfg.HKSV && cfg.ProxyURL == ""
	srv.cameraActive = cfg.HomeKitCameraActive == nil || *cfg.HomeKitCameraActive
	srv.prebuffer = cfg.Prebuffer
	if srv.prebuffer == 0 {
		srv.prebuffer = 4 * time.Second
	}
	if srv.prebuffer < time.Second || srv.prebuffer > 30*time.Second {
		return nil, errors.New("hksv: prebuffer must be between 1 and 30 seconds")
	}

	if cfg.ProxyURL != "" {
		// Proxy mode: no local accessory
		srv.proxyURL = cfg.ProxyURL
	} else if cfg.HKSV {
		if srv.motionThreshold <= 0 {
			srv.motionThreshold = defaultThreshold
		}
		srv.log.Debug().Str("stream", cfg.StreamName).Str("motion", cfg.MotionMode).
			Float64("threshold", srv.motionThreshold).Msg("[hksv] HKSV mode")

		state := camera.DefaultOperatingState
		if cfg.RecordingAudioActive != nil {
			state.RecordingAudioActive = *cfg.RecordingAudioActive
		}
		if cfg.HomeKitCameraActive != nil {
			state.HomeKitCameraActive = *cfg.HomeKitCameraActive
		}
		if cfg.EventSnapshotsActive != nil {
			state.EventSnapshotsActive = *cfg.EventSnapshotsActive
		}
		if cfg.PeriodicSnapshotsActive != nil {
			state.PeriodicSnapshotsActive = *cfg.PeriodicSnapshotsActive
		}

		if cfg.CategoryID == "doorbell" {
			srv.accessory = camera.NewHKSVDoorbellAccessory("AlexxIT", "go2rtc", name, "-", cfg.Version, state, recordingAttrs(cfg.RecordingResolution)...)
		} else {
			srv.accessory = camera.NewHKSVAccessory("AlexxIT", "go2rtc", name, "-", cfg.Version, state, recordingAttrs(cfg.RecordingResolution)...)
		}
		if srv.recordingActive {
			srv.accessory.GetService("204").GetCharacter("B0").Value = 1
		}
		if ch := srv.accessory.GetCharacter(camera.TypeSupportedCameraRecordingConfiguration); ch != nil {
			var v camera.SupportedCameraRecordingConfiguration
			if err := ch.ReadTLV8(&v); err != nil {
				return nil, err
			}
			v.PrebufferLength = uint32(srv.prebuffer.Milliseconds())
			if err := ch.Write(v); err != nil {
				return nil, err
			}
		}
	} else {
		srv.accessory = camera.NewAccessory("AlexxIT", "go2rtc", name, "-", cfg.Version)
	}

	// Remove Speaker service unless explicitly enabled (default: disabled)
	if (cfg.Speaker == nil || !*cfg.Speaker) && srv.accessory != nil {
		filtered := srv.accessory.Services[:0]
		for _, svc := range srv.accessory.Services {
			if svc.Type != "113" { // 113 = Speaker
				filtered = append(filtered, svc)
			}
		}
		srv.accessory.Services = filtered
		srv.accessory.InitIID() // recalculate IIDs
	}

	// A paired controller only re-reads /accessories when the mDNS config
	// number changes. Advertising a constant "1" means any change to the
	// service list - enabling HKSV, adding the Speaker, switching to
	// doorbell - stays invisible to an already-paired Home Hub, which is
	// why users otherwise have to re-pair the camera. Derive it from the
	// accessory database so the change is actually picked up.
	if srv.accessory != nil {
		srv.mdns.Info[hap.TXTConfigNumber] = configNumber(srv.accessory)
	}

	return srv, nil
}

// configNumber derives the HAP c# TXT value from the accessory database, so
// it changes if and only if the database does.
//
// HAP strictly wants a persisted counter that increments on every change;
// a hash gives the same "did it change" signal without any state to store,
// at the cost of not being monotonic.
func configNumber(acc *hap.Accessory) string {
	b, err := json.Marshal(acc)
	if err != nil {
		return "1"
	}
	sum := sha256.Sum256(b)
	// c# is a uint16 and must be >= 1
	return strconv.Itoa(int(binary.BigEndian.Uint16(sum[:2]))%65535 + 1)
}

// MDNSEntry returns the mDNS service entry for advertisement.
func (s *Server) MDNSEntry() *mdns.ServiceEntry {
	return s.mdns
}

// Accessory returns the HAP accessory.
func (s *Server) Accessory() *hap.Accessory {
	return s.accessory
}

// StreamName returns the configured stream name.
func (s *Server) StreamName() string {
	return s.stream
}

func (s *Server) MarshalJSON() ([]byte, error) {
	v := struct {
		Name       string `json:"name"`
		DeviceID   string `json:"device_id"`
		Paired     int    `json:"paired,omitempty"`
		CategoryID string `json:"category_id,omitempty"`
		SetupCode  string `json:"setup_code,omitempty"`
		SetupID    string `json:"setup_id,omitempty"`
		Conns      []any  `json:"connections,omitempty"`
	}{
		Name:       s.mdns.Name,
		DeviceID:   s.mdns.Info[hap.TXTDeviceID],
		CategoryID: s.mdns.Info[hap.TXTCategory],
		Paired:     len(s.pairings),
		Conns:      s.conns,
	}
	if v.Paired == 0 {
		v.SetupCode = s.hap.Pin
		v.SetupID = s.setupID
	}
	return json.Marshal(v)
}

// Handle processes an incoming HAP connection (called from your HTTP server).
func (s *Server) Handle(w http.ResponseWriter, r *http.Request) {
	conn, rw, err := w.(http.Hijacker).Hijack()
	if err != nil {
		return
	}

	defer conn.Close()

	// Fix reading from Body after Hijack.
	r.Body = io.NopCloser(rw)

	switch r.RequestURI {
	case hap.PathPairSetup:
		id, key, err := s.hap.PairSetup(r, rw)
		if err != nil {
			s.log.Error().Err(err).Caller().Send()
			return
		}

		s.AddPair(id, key, hap.PermissionAdmin)

	case hap.PathPairVerify:
		id, key, err := s.hap.PairVerify(r, rw)
		if err != nil {
			s.log.Debug().Err(err).Caller().Send()
			return
		}

		s.log.Debug().Str("stream", s.stream).Str("client_id", id).Msgf("[hksv] %s: new conn", conn.RemoteAddr())

		controller, err := hap.NewConn(conn, rw, key, false)
		if err != nil {
			s.log.Error().Err(err).Caller().Send()
			return
		}

		s.AddConn(controller)
		defer s.DelConn(controller)

		// start motion on first Home Hub connection
		switch s.motionMode {
		case "detect":
			go s.startMotionDetector()
		case "continuous":
			go s.startContinuousMotion()
		}

		go s.prepareHKSVConsumer()

		var handler homekit.HandlerFunc

		switch {
		case s.accessory != nil:
			handler = homekit.ServerHandler(s)
		case s.proxyURL != "":
			client, err := hap.Dial(s.proxyURL)
			if err != nil {
				s.log.Error().Err(err).Caller().Send()
				return
			}
			handler = homekit.ProxyHandler(s, client.Conn)
		}

		s.log.Debug().Str("stream", s.stream).Msgf("[hksv] handler started for %s", conn.RemoteAddr())

		if err = handler(controller); err != nil {
			if errors.Is(err, io.EOF) || isClosedConnErr(err) {
				s.log.Debug().Str("stream", s.stream).Msgf("[hksv] %s: connection closed", conn.RemoteAddr())
			} else {
				s.log.Error().Err(err).Str("stream", s.stream).Caller().Send()
			}
			return
		}
	}
}

// AddConn registers a connection for tracking.
func (s *Server) AddConn(v any) {
	s.log.Trace().Str("stream", s.stream).Msgf("[hksv] add conn %s", connLabel(v))
	s.mu.Lock()
	s.conns = append(s.conns, v)
	s.mu.Unlock()
}

// DelConn unregisters a connection.
func (s *Server) DelConn(v any) {
	s.log.Trace().Str("stream", s.stream).Msgf("[hksv] del conn %s", connLabel(v))
	s.mu.Lock()
	if i := slices.Index(s.conns, v); i >= 0 {
		s.conns = slices.Delete(s.conns, i, i+1)
	}
	s.mu.Unlock()
}

// connLabel returns a short human-readable label for a connection.
func connLabel(v any) string {
	switch v := v.(type) {
	case *hap.Conn:
		return "hap " + v.RemoteAddr().String()
	case *hds.Conn:
		return "hds " + v.RemoteAddr().String()
	}
	if s, ok := v.(fmt.Stringer); ok {
		return s.String()
	}
	return fmt.Sprintf("%T", v)
}

func (s *Server) UpdateStatus() {
	if len(s.pairings) == 0 {
		s.mdns.Info[hap.TXTStatusFlags] = hap.StatusNotPaired
	} else {
		s.mdns.Info[hap.TXTStatusFlags] = hap.StatusPaired
	}
}

func (s *Server) pairIndex(id string) int {
	for i, pairing := range s.pairings {
		q, err := url.ParseQuery(pairing)
		if err == nil && q.Get("client_id") == id {
			return i
		}
	}
	return -1
}

func (s *Server) GetPair(id string) []byte {
	s.mu.Lock()
	defer s.mu.Unlock()

	if i := s.pairIndex(id); i >= 0 {
		query, _ := url.ParseQuery(s.pairings[i])
		b, _ := hex.DecodeString(query.Get("client_public"))
		return b
	}
	return nil
}

func (s *Server) AddPair(id string, public []byte, permissions byte) {
	s.log.Debug().Str("stream", s.stream).Msg("[hksv] added pairing")

	s.mu.Lock()
	if s.pairIndex(id) < 0 {
		s.pairings = append(s.pairings, fmt.Sprintf(
			"client_id=%s&client_public=%x&permissions=%d", id, public, permissions,
		))
		s.UpdateStatus()
		s.savePairings()
	}
	s.mu.Unlock()
}

func (s *Server) DelPair(id string) {
	s.log.Debug().Str("stream", s.stream).Msgf("[hksv] del pair id=%s", id)

	s.mu.Lock()
	if i := s.pairIndex(id); i >= 0 {
		s.pairings = append(s.pairings[:i], s.pairings[i+1:]...)
		s.UpdateStatus()
		s.savePairings()
	}
	s.mu.Unlock()
}

func (s *Server) savePairings() {
	if s.store != nil {
		if err := s.store.SavePairings(s.stream, s.pairings); err != nil {
			s.log.Error().Str("stream", s.stream).Msg("[hksv] cannot save pairings")
		}
	}
}

func (s *Server) GetAccessories(_ net.Conn) []*hap.Accessory {
	s.log.Trace().Str("stream", s.stream).Msg("[hksv] GET /accessories")
	return []*hap.Accessory{s.accessory}
}

func (s *Server) GetCharacteristic(conn net.Conn, aid uint8, iid uint64) any {
	s.log.Trace().Str("stream", s.stream).Msgf("[hksv] get char aid=%d iid=0x%x", aid, iid)

	char := s.accessory.GetCharacterByID(iid)
	if char == nil {
		s.log.Warn().Msgf("[hksv] get unknown characteristic: %d", iid)
		return nil
	}

	switch char.Type {
	case camera.TypeSetupEndpoints:
		if s.liveStream != nil {
			return s.liveStream.GetEndpointsResponse()
		}
		return nil
	}

	return char.Value
}

func (s *Server) SetCharacteristic(conn net.Conn, aid uint8, iid uint64, value any) {
	s.log.Trace().Str("stream", s.stream).Msgf("[hksv] set char aid=%d iid=0x%x", aid, iid)

	char := s.accessory.GetCharacterByID(iid)
	if char == nil {
		s.log.Warn().Msgf("[hksv] set unknown characteristic: %d", iid)
		return
	}

	switch char.Type {
	case camera.TypeSetupEndpoints:
		if s.liveStream == nil {
			return
		}
		var offer camera.SetupEndpointsRequest
		if err := tlv8.UnmarshalBase64(value, &offer); err != nil {
			return
		}
		resp, err := s.liveStream.SetupEndpoints(conn, &offer)
		if err != nil {
			s.log.Error().Err(err).Msg("[hksv] setup endpoints failed")
			return
		}
		// Keep the latest response in characteristic value for write-response (r=true)
		// and subsequent GET /characteristics reads.
		char.Value = resp

	case camera.TypeSelectedStreamConfiguration:
		if s.liveStream == nil {
			return
		}
		var conf camera.SelectedStreamConfiguration
		if err := tlv8.UnmarshalBase64(value, &conf); err != nil {
			return
		}
		s.log.Trace().Str("stream", s.stream).Msgf("[hksv] stream id=%x cmd=%d", conf.Control.SessionID, conf.Control.Command)

		switch conf.Control.Command {
		case camera.SessionCommandEnd:
			_ = s.liveStream.StopStream(conf.Control.SessionID, s)
		case camera.SessionCommandStart:
			if !s.cameraOn() {
				return
			}
			_ = s.liveStream.StartStream(s.stream, &conf, s)
		}

	case camera.TypeSetupDataStreamTransport:
		var req camera.SetupDataStreamTransportRequest
		if err := tlv8.UnmarshalBase64(value, &req); err != nil {
			s.log.Error().Err(err).Str("stream", s.stream).Msg("[hksv] parse ch131 failed")
			return
		}

		s.log.Debug().Str("stream", s.stream).Uint8("cmd", req.SessionCommandType).
			Uint8("transport", req.TransportType).Msg("[hksv] DataStream setup")

		if req.SessionCommandType != 0 {
			s.log.Debug().Str("stream", s.stream).Msg("[hksv] DataStream close request")
			s.mu.Lock()
			session := s.hksvSession
			s.mu.Unlock()
			if session != nil {
				session.Close()
			}
			return
		}

		hapConn, ok := conn.(*hap.Conn)
		if !ok || req.TransportType != 0 || len(req.ControllerKeySalt) != 32 {
			return
		}
		accessoryKeySalt := core.RandString(32, 0)
		combinedSalt := req.ControllerKeySalt + accessoryKeySalt

		ln, err := s.listenHDS(hapConn.LocalAddr())
		if err != nil {
			s.log.Error().Err(err).Str("stream", s.stream).Msg("[hksv] listen failed")
			return
		}
		port := ln.Addr().(*net.TCPAddr).Port

		resp := camera.SetupDataStreamTransportResponse{
			Status:           0,
			AccessoryKeySalt: accessoryKeySalt,
		}
		resp.TransportTypeSessionParameters.TCPListeningPort = uint16(port)

		v, err := tlv8.MarshalBase64(resp)
		if err != nil {
			ln.Close()
			return
		}
		char.Value = v

		s.log.Debug().Str("stream", s.stream).Int("port", port).Msg("[hksv] listening for HDS")

		go s.acceptHDS(hapConn, ln, combinedSalt)

	case camera.TypeSelectedCameraRecordingConfiguration:
		// Log what the controller actually selected. It picks one of the
		// advertised configurations per camera, and a clip that does not
		// match the selection is discarded without any error.
		var sel camera.SelectedCameraRecordingConfiguration
		if str, ok := value.(string); ok {
			if err := tlv8.UnmarshalBase64(str, &sel); err != nil {
				s.log.Warn().Err(err).Str("stream", s.stream).Msg("[hksv] selected recording config: decode")
			} else {
				e := s.log.Info().Str("stream", s.stream).Str("motion", s.motionMode).
					Uint32("prebuffer_ms", sel.GeneralConfig.PrebufferLength).
					Uint64("trigger", sel.GeneralConfig.EventTriggerOptions).
					Uint32("fragment_ms", sel.GeneralConfig.MediaContainerConfigurations.MediaContainerParameters.FragmentLength)
				e = e.Interface("video", map[string]any{
					"profile": sel.VideoConfig.CodecParams.ProfileID, "level": sel.VideoConfig.CodecParams.Level,
					"bitrate": sel.VideoConfig.CodecParams.Bitrate, "iframe_ms": sel.VideoConfig.CodecParams.IFrameInterval,
					"attrs": sel.VideoConfig.CodecAttrs,
				})
				e = e.Interface("audio", map[string]any{"codec": sel.AudioConfig.CodecType, "params": sel.AudioConfig.CodecParams})
				e.Msg("[hksv] selected recording config")
			}
		}
		char.Value = value

		switch s.motionMode {
		case "continuous":
			go s.startContinuousMotion()
		case "detect":
			go s.startMotionDetector()
		}

	case "B0", "21B":
		if char.Type == "B0" {
			service := s.accessory.GetService("204")
			if service == nil || service.GetCharacter("B0") != char {
				char.Value = value // RTP Active is not Recording Active.
				return
			}
		}
		active, ok := boolCharacteristic(value)
		if !ok {
			return
		}
		char.Value = value
		s.mu.Lock()
		if char.Type == "B0" {
			s.recordingActive = active
		} else {
			s.cameraActive = active
		}
		prepared, session := s.preparedConsumer, s.hksvSession
		if !active {
			s.preparedConsumer = nil
		}
		s.mu.Unlock()
		if active {
			go s.prepareHKSVConsumer()
		} else {
			if session != nil {
				session.Close()
			}
			if prepared != nil {
				s.streams.RemoveConsumer(s.recordingStream, prepared)
				_ = prepared.Stop()
			}
		}
		s.saveCharacteristic(char.Type, value)

	case "226":
		audio, ok := boolCharacteristic(value)
		if !ok {
			return
		}
		s.mu.Lock()
		changed := s.recordingAudio != audio
		s.recordingAudio = audio
		prepared, session := s.preparedConsumer, s.hksvSession
		if changed {
			s.preparedConsumer = nil
		}
		s.mu.Unlock()
		char.Value = value
		s.saveCharacteristic(char.Type, value)
		if changed {
			if session != nil {
				session.Close()
			}
			if prepared != nil {
				s.streams.RemoveConsumer(s.recordingStream, prepared)
				_ = prepared.Stop()
			}
			go s.prepareHKSVConsumer()
		}
	case "223", "225":
		char.Value = value
		s.saveCharacteristic(char.Type, value)

	default:
		char.Value = value
	}
}

// saveCharacteristic persists a controller-writable toggle so it survives a
// restart. HAP delivers bool-formatted characteristics as JSON bool and
// uint8-formatted ones (like "226") as JSON number, decoded to float64 - so
// both representations need handling here.
func (s *Server) saveCharacteristic(charType string, value any) {
	if s.store == nil {
		return
	}

	var b bool
	switch v := value.(type) {
	case bool:
		b = v
	case float64:
		b = v != 0
	default:
		s.log.Warn().Str("stream", s.stream).Str("char", charType).
			Msgf("[hksv] save characteristic: unexpected value type %T", value)
		return
	}

	if err := s.store.SaveCharacteristic(s.stream, charType, b); err != nil {
		s.log.Error().Err(err).Str("stream", s.stream).Str("char", charType).Msg("[hksv] save characteristic failed")
	}
}

func (s *Server) GetImage(conn net.Conn, width, height int) []byte {
	started := time.Now()
	s.log.Trace().Str("stream", s.stream).Msgf("[hksv] get image width=%d height=%d", width, height)

	if s.snapshots == nil || !s.cameraOn() {
		return nil
	}

	var b []byte
	var err error
	if fast, ok := s.snapshots.(H264SnapshotProvider); ok {
		s.snapshotMu.Lock()
		frame := s.snapshotH264
		if time.Since(s.snapshotAt) > 8*time.Second {
			frame = nil
		}
		s.snapshotMu.Unlock()
		b, err = fast.GetSnapshotFromH264(s.stream, width, height, frame)
	} else {
		b, err = s.snapshots.GetSnapshot(s.stream, width, height)
	}
	if err != nil {
		s.log.Debug().Err(err).Str("stream", s.stream).Dur("elapsed", time.Since(started)).Msg("[hksv] snapshot failed")
		return nil
	}
	s.log.Debug().Str("stream", s.stream).Int("bytes", len(b)).Dur("elapsed", time.Since(started)).Msg("[hksv] snapshot ready")
	return b
}

// SetMotionDetected triggers or clears the motion detected characteristic.
func (s *Server) SetMotionDetected(detected bool) {
	if s.accessory == nil {
		s.log.Warn().Str("stream", s.stream).Msg("[hksv] SetMotionDetected: accessory is nil")
		return
	}
	char := s.accessory.GetCharacter("22") // MotionDetected
	if char == nil {
		s.log.Warn().Str("stream", s.stream).Msg("[hksv] SetMotionDetected: char 22 (MotionDetected) not found")
		return
	}
	s.mu.Lock()
	if s.motionActive && !detected {
		s.motionEnded = time.Now()
	}
	s.motionActive = detected
	s.mu.Unlock()
	char.Value = detected
	listeners := char.ListenerCount()
	err := char.NotifyListeners(nil)
	s.log.Debug().Str("stream", s.stream).Bool("motion", detected).
		Int("listeners", listeners).Err(err).Msg("[hksv] motion")
}

// MotionDetected returns the current motion detected state.
func (s *Server) MotionDetected() bool {
	if s.accessory == nil {
		return false
	}
	char := s.accessory.GetCharacter("22") // MotionDetected
	if char == nil {
		return false
	}
	v, _ := char.Value.(bool)
	return v
}

// TriggerDoorbell triggers a doorbell press event.
func (s *Server) TriggerDoorbell() {
	if s.accessory == nil {
		return
	}
	char := s.accessory.GetCharacter("73") // ProgrammableSwitchEvent
	if char == nil {
		return
	}
	char.Value = 0 // SINGLE_PRESS
	_ = char.NotifyListeners(nil)
	s.log.Debug().Str("stream", s.stream).Msg("[hksv] doorbell")
}

// acceptHDS opens a TCP listener for the HDS DataStream connection from the Home Hub
func (s *Server) listenHDS(local net.Addr) (*net.TCPListener, error) {
	if len(s.hdsPorts) == 0 {
		return net.ListenTCP("tcp", nil)
	}

	// Bind on the same local address the controller used for HAP.
	localTCP, _ := local.(*net.TCPAddr)
	var lastErr error
	for _, port := range s.hdsPorts {
		addr := &net.TCPAddr{Port: int(port)}
		if localTCP != nil {
			addr.IP, addr.Zone = localTCP.IP, localTCP.Zone
		}
		listener, err := net.ListenTCP("tcp", addr)
		if err == nil {
			return listener, nil
		}
		lastErr = err
	}
	return nil, fmt.Errorf("hksv: no configured HDS port available: %w", lastErr)
}

func (s *Server) acceptHDS(hapConn *hap.Conn, ln net.Listener, salt string) {
	defer ln.Close()

	if tcpLn, ok := ln.(*net.TCPListener); ok {
		_ = tcpLn.SetDeadline(time.Now().Add(30 * time.Second))
	}

	rawConn, err := ln.Accept()
	if err != nil {
		s.log.Error().Err(err).Str("stream", s.stream).Msg("[hksv] accept failed")
		return
	}
	defer rawConn.Close()

	hdsConn, err := hds.NewConn(rawConn, hapConn.SharedKey, salt, false)
	if err != nil {
		s.log.Error().Err(err).Str("stream", s.stream).Msg("[hksv] hds conn failed")
		return
	}

	s.AddConn(hdsConn)
	defer s.DelConn(hdsConn)

	session := newHKSVSession(s, hapConn, hdsConn)

	s.mu.Lock()
	previous := s.hksvSession
	s.hksvSession = session
	s.mu.Unlock()
	if previous != nil {
		previous.Close()
	}

	defer func() {
		s.mu.Lock()
		if s.hksvSession == session {
			s.hksvSession = nil
		}
		s.mu.Unlock()
		session.Close()
	}()

	s.log.Debug().Str("stream", s.stream).Msg("[hksv] session started")

	if err := session.Run(); err != nil {
		s.log.Debug().Err(err).Str("stream", s.stream).Msg("[hksv] session ended")
	}
}

// prepareHKSVConsumer pre-starts a consumer and adds it to the stream.
func boolCharacteristic(v any) (bool, bool) {
	switch n := v.(type) {
	case bool:
		return n, true
	case float64:
		return n == 1, n == 0 || n == 1
	case int:
		return n == 1, n == 0 || n == 1
	case uint8:
		return n == 1, n == 0 || n == 1
	default:
		return false, false
	}
}

func (s *Server) cameraOn() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return !s.nativeRecording || s.cameraActive
}

func (s *Server) canRecord() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return !s.nativeRecording || (s.cameraActive && s.recordingActive)
}

// End after a short post-roll on the next complete GOP, or bound long events.
func (s *Server) endRecording(start, now time.Time) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return now.Sub(start) >= 3*time.Minute ||
		(!s.motionActive && now.Sub(s.motionEnded) >= 2*time.Second && now.Sub(start) >= 4*time.Second)
}

func (s *Server) newRecordingConsumer() *HKSVConsumer {
	s.mu.Lock()
	audio := !s.nativeRecording || s.recordingAudio
	s.mu.Unlock()
	c := NewHKSVConsumer(s.log, s.stream)
	if s.nativeRecording {
		c.endRecording = s.endRecording
		if _, ok := s.snapshots.(H264SnapshotProvider); ok && s.recordingStream == s.stream {
			c.onSnapshotKeyframe = func(frame []byte) {
				s.snapshotMu.Lock()
				s.snapshotH264, s.snapshotAt = frame, time.Now()
				s.snapshotMu.Unlock()
			}
		}
	}
	if !audio {
		c.Medias = c.Medias[:1]
	}
	return c
}

func (s *Server) prepareHKSVConsumer() {
	s.mu.Lock()
	if !s.nativeRecording || s.prebuffer <= 0 || !s.cameraActive || !s.recordingActive ||
		s.preparing || s.preparedConsumer != nil || s.streams == nil {
		s.mu.Unlock()
		return
	}
	s.preparing = true
	s.mu.Unlock()

	consumer := s.newRecordingConsumer()
	consumer.prebuffer = s.prebuffer
	err := s.streams.AddConsumer(s.recordingStream, consumer)

	s.mu.Lock()
	s.preparing = false
	keep := err == nil && s.cameraActive && s.recordingActive
	if keep {
		s.preparedConsumer = consumer
	}
	s.mu.Unlock()
	if err == nil && !keep {
		s.streams.RemoveConsumer(s.recordingStream, consumer)
	}
	if !keep {
		_ = consumer.Stop()
	}
}

func (s *Server) takePreparedConsumer() *HKSVConsumer {
	s.mu.Lock()
	defer s.mu.Unlock()
	consumer := s.preparedConsumer
	s.preparedConsumer = nil
	return consumer
}

func (s *Server) startMotionDetector() {
	s.mu.Lock()
	if s.motionDetector != nil {
		s.mu.Unlock()
		return
	}
	// motion: ON/OFF and the ratio log lines otherwise carry no stream field,
	// which makes them unattributable with more than one camera running.
	det := NewMotionDetector(s.motionThreshold, s.SetMotionDetected, s.log.With().Str("stream", s.stream).Logger())
	s.motionDetector = det
	s.mu.Unlock()

	s.AddConn(det)

	if err := s.streams.AddConsumer(s.stream, det); err != nil {
		s.log.Error().Err(err).Str("stream", s.stream).Msg("[hksv] motion detector add consumer failed")
		s.DelConn(det)
		s.mu.Lock()
		s.motionDetector = nil
		s.mu.Unlock()
		return
	}

	s.log.Debug().Str("stream", s.stream).Msg("[hksv] motion detector started")

	_, _ = det.WriteTo(nil) // blocks until Stop()

	s.streams.RemoveConsumer(s.stream, det)
	s.DelConn(det)

	s.mu.Lock()
	if s.motionDetector == det {
		s.motionDetector = nil
	}
	s.mu.Unlock()

	s.log.Debug().Str("stream", s.stream).Msg("[hksv] motion detector stopped")
}

func (s *Server) stopMotionDetector() {
	s.mu.Lock()
	det := s.motionDetector
	s.mu.Unlock()
	if det != nil {
		_ = det.Stop()
	}
}

func (s *Server) startContinuousMotion() {
	s.mu.Lock()
	if s.continuousMotion {
		s.mu.Unlock()
		return
	}
	s.continuousMotion = true
	s.mu.Unlock()

	s.log.Debug().Str("stream", s.stream).Msg("[hksv] continuous motion started")

	// delay to allow Home Hub to subscribe to events
	time.Sleep(5 * time.Second)

	s.SetMotionDetected(true)

	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()

	for range ticker.C {
		if s.accessory == nil {
			return
		}
		s.SetMotionDetected(true)
	}
}

// isClosedConnErr checks if the error is a "use of closed network connection" error.
// This happens when the remote side (e.g., iPhone) closes the TCP connection.
func isClosedConnErr(err error) bool {
	if err == nil {
		return false
	}
	return strings.Contains(err.Error(), "use of closed network connection")
}

// recordingAttrs parses a "WIDTHxHEIGHT" override into what the accessory
// should advertise. An empty or malformed value keeps the defaults.
func recordingAttrs(res string) []camera.VideoCodecAttributes {
	if res == "" {
		return nil
	}

	w, h, ok := strings.Cut(res, "x")
	width, err1 := strconv.Atoi(w)
	height, err2 := strconv.Atoi(h)
	if !ok || err1 != nil || err2 != nil || width <= 0 || height <= 0 || width > 65535 || height > 65535 {
		return nil
	}

	return []camera.VideoCodecAttributes{
		{Width: uint16(width), Height: uint16(height), Framerate: 30},
	}
}
