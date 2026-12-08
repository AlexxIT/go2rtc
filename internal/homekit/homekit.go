package homekit

import (
	"crypto/subtle"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/AlexxIT/go2rtc/internal/api"
	"github.com/AlexxIT/go2rtc/internal/app"
	"github.com/AlexxIT/go2rtc/internal/srtp"
	"github.com/AlexxIT/go2rtc/internal/streams"
	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/hap"
	"github.com/AlexxIT/go2rtc/pkg/hap/camera"
	"github.com/AlexxIT/go2rtc/pkg/hap/tlv8"
	"github.com/AlexxIT/go2rtc/pkg/hksv"
	"github.com/AlexxIT/go2rtc/pkg/homekit"
	"github.com/AlexxIT/go2rtc/pkg/mdns"
	"github.com/rs/zerolog"
)

func Init() {
	var cfg struct {
		Mod map[string]struct {
			Pin                  string   `yaml:"pin"`
			Name                 string   `yaml:"name"`
			DeviceID             string   `yaml:"device_id"`
			DevicePrivate        string   `yaml:"device_private"`
			CategoryID           string   `yaml:"category_id"`
			Pairings             []string `yaml:"pairings"`
			PrebufferSeconds     int      `yaml:"prebuffer_seconds"`
			HKSV                 bool     `yaml:"hksv"`
			Motion               string   `yaml:"motion"`
			MotionToken          string   `yaml:"motion_token"`
			MotionThreshold      float64  `yaml:"motion_threshold"`
			MotionHoldTime       float64  `yaml:"motion_hold_time"`
			MotionPixelThreshold float64  `yaml:"motion_pixel_threshold"`
			MotionStream         string   `yaml:"motion_stream"`
			OnvifURL             string   `yaml:"onvif_url"`
			// OnvifTopic selects which ONVIF events drive motion, as a
			// substring of the event topic. Empty uses the standard motion
			// topics. Set this to use a camera's own analytics instead, e.g.
			// "ObjectAnalytics/Device1Scenario1" for an Axis AOA scenario.
			// Accepts a list to trigger on any of several, such as a person
			// detector plus plain motion.
			OnvifTopic multiString `yaml:"onvif_topic"`
			// OnvifItems are the SimpleItem names carrying the state. Empty
			// uses IsMotion, State and active, which covers every camera
			// tested; only needed for a device that reports under some other
			// name.
			OnvifItems []string `yaml:"onvif_items"`
			// RecordingResolution is what the accessory advertises for
			// recording, as "WIDTHxHEIGHT". Cameras with a non-16:9 sensor
			// need this to avoid cropping away the useful part of the frame.
			HDSPorts            []uint16 `yaml:"hds_ports"`
			RecordingStream     string   `yaml:"recording_stream"`
			RecordingResolution string   `yaml:"recording_resolution"`
			Speaker             *bool    `yaml:"speaker"`

			// Persisted controller-set toggles. These are written back by
			// SaveCharacteristic whenever Home flips one of these switches,
			// and read here on the next startup so a config change (which
			// restarts the whole process) doesn't silently revert them.
			RecordingActive         *bool `yaml:"recording_active"`
			RecordingAudioActive    *bool `yaml:"recording_audio_active"`
			HomeKitCameraActive     *bool `yaml:"homekit_camera_active"`
			EventSnapshotsActive    *bool `yaml:"event_snapshots_active"`
			PeriodicSnapshotsActive *bool `yaml:"periodic_snapshots_active"`
		} `yaml:"homekit"`
		FFmpeg struct {
			Bin string `yaml:"bin"`
		} `yaml:"ffmpeg"`
	}
	cfg.FFmpeg.Bin = "ffmpeg"
	app.LoadConfig(&cfg)

	log = app.GetLogger("homekit")

	streams.HandleFunc("homekit", streamHandler)

	api.HandleFunc("api/homekit", apiHomekit)
	api.HandleFunc("api/homekit/accessories", apiHomekitAccessories)
	api.HandleFunc("api/homekit/motion", apiMotion)
	api.HandleFunc("api/discovery/homekit", apiDiscovery)

	if cfg.Mod == nil {
		return
	}

	motionTokens = map[string]string{}
	hosts = map[string]*hksv.Server{}
	servers = map[string]*hksv.Server{}
	var entries []*mdns.ServiceEntry

	for id, conf := range cfg.Mod {
		stream := streams.Get(id)
		if stream == nil {
			log.Warn().Msgf("[homekit] missing stream: %s", id)
			continue
		}

		var proxyURL string
		if url := findHomeKitURL(stream.Sources()); url != "" {
			proxyURL = url
		}

		if conf.HKSV && conf.RecordingStream != "" && streams.Get(conf.RecordingStream) == nil {
			log.Warn().Str("stream", id).Msg("[homekit] unknown HKSV recording stream")
			continue
		}

		// The ONVIF and pixel watchers signal motion externally to hksv.Server.
		motionMode := conf.Motion
		if motionMode == "onvif" || motionMode == "pixels" {
			motionMode = "api"
		}

		srv, err := hksv.NewServer(hksv.Config{
			StreamName:          id,
			Pin:                 conf.Pin,
			Name:                conf.Name,
			DeviceID:            conf.DeviceID,
			DevicePrivate:       conf.DevicePrivate,
			CategoryID:          conf.CategoryID,
			Pairings:            conf.Pairings,
			ProxyURL:            proxyURL,
			HKSV:                conf.HKSV,
			Prebuffer:           time.Duration(conf.PrebufferSeconds) * time.Second,
			MotionMode:          motionMode,
			MotionThreshold:     conf.MotionThreshold,
			RecordingResolution: conf.RecordingResolution,
			RecordingStream:     conf.RecordingStream,
			HDSPorts:            conf.HDSPorts,
			Speaker:             conf.Speaker,

			RecordingActive:         conf.RecordingActive,
			RecordingAudioActive:    conf.RecordingAudioActive,
			HomeKitCameraActive:     conf.HomeKitCameraActive,
			EventSnapshotsActive:    conf.EventSnapshotsActive,
			PeriodicSnapshotsActive: conf.PeriodicSnapshotsActive,
			UserAgent:               app.UserAgent,
			Version:                 app.Version,
			Streams:                 &go2rtcStreamProvider{},
			Store:                   &go2rtcPairingStore{},
			Snapshots:               &go2rtcSnapshotProvider{},
			LiveStream:              &go2rtcLiveStreamHandler{},
			Logger:                  log,
			Port:                    uint16(api.Port),
		})
		if err != nil {
			log.Error().Err(err).Str("stream", id).Msg("[homekit] create server failed")
			continue
		}

		// Start ONVIF motion watcher if configured.
		if conf.HKSV && conf.Motion == "onvif" {
			onvifURL := conf.OnvifURL
			if onvifURL == "" {
				sources := stream.Sources()
				log.Debug().Str("stream", id).
					Msg("[homekit] onvif motion: searching for ONVIF URL in stream sources")
				onvifURL = findOnvifURL(sources)
			}
			if onvifURL == "" {
				log.Warn().Str("stream", id).Msg("[homekit] onvif motion: no ONVIF URL found, set onvif_url or use onvif:// stream source")
			} else {
				holdTime := time.Duration(conf.MotionHoldTime) * time.Second
				if holdTime <= 0 {
					holdTime = 30 * time.Second
				}
				log.Info().Str("stream", id).
					Dur("hold_time", holdTime).Strs("topics", conf.OnvifTopic).
					Msg("[homekit] starting ONVIF motion watcher")
				startOnvifMotionWatcher(srv, onvifURL, holdTime, conf.OnvifTopic, conf.OnvifItems, log)
			}
		}

		if conf.HKSV && proxyURL == "" && conf.Motion == "pixels" {
			motionStream := stream
			if conf.MotionStream != "" {
				motionStream = streams.Get(conf.MotionStream)
			}
			motionLog := log.With().Str("stream", id).Logger()
			if motionStream == nil {
				motionLog.Warn().Msg("[homekit] unknown pixel motion stream")
			} else {
				hold := time.Duration(conf.MotionHoldTime * float64(time.Second))
				startPixelMotionWatcher(motionStream, cfg.FFmpeg.Bin, conf.MotionPixelThreshold, hold, srv.SetMotionDetected, motionLog)
			}
		}

		if conf.HKSV && proxyURL == "" && conf.Motion == "api" && conf.MotionToken != "" {
			motionTokens[id] = conf.MotionToken
		}
		entry := srv.MDNSEntry()
		entries = append(entries, entry)

		host := entry.Host(mdns.ServiceHAP)
		hosts[host] = srv
		servers[id] = srv

		log.Trace().Msgf("[homekit] new server: %s", entry)
	}

	// Exempt from API auth: a HomeKit controller cannot send Basic
	// credentials, so these 401 and pairing silently fails when
	// api.username is set. See api.HandleFuncNoAuth.
	api.HandleFuncNoAuth(hap.PathPairSetup, hapHandler)
	api.HandleFuncNoAuth(hap.PathPairVerify, hapHandler)

	go func() {
		if err := mdns.Serve(mdns.ServiceHAP, entries); err != nil {
			log.Error().Err(err).Caller().Send()
		}
	}()
}

var log zerolog.Logger
var hosts map[string]*hksv.Server
var servers map[string]*hksv.Server

// go2rtcStreamProvider implements hksv.StreamProvider
type go2rtcStreamProvider struct{}

func (p *go2rtcStreamProvider) AddConsumer(name string, cons core.Consumer) error {
	stream := streams.Get(name)
	if stream == nil {
		return errors.New("stream not found: " + name)
	}
	if err := stream.AddConsumer(cons); err != nil {
		return err
	}
	// go2rtc attaches every matching track synchronously. A video-only
	// recording should not wait for an audio track that will never arrive.
	if recording, ok := cons.(*hksv.HKSVConsumer); ok {
		recording.TracksAdded()
	}
	return nil
}

func (p *go2rtcStreamProvider) RemoveConsumer(name string, cons core.Consumer) {
	if s := streams.Get(name); s != nil {
		s.RemoveConsumer(cons)
	}
}

// go2rtcPairingStore implements hksv.PairingStore
type go2rtcPairingStore struct{}

func (s *go2rtcPairingStore) SavePairings(name string, pairings []string) error {
	return app.PatchConfig([]string{"homekit", name, "pairings"}, pairings)
}

// characteristicConfigKeys maps a HAP characteristic type to the yaml key it
// gets persisted under, for controller-set toggles that must survive a
// restart (see PairingStore).
var characteristicConfigKeys = map[string]string{
	"B0":  "recording_active",
	"226": "recording_audio_active",
	"21B": "homekit_camera_active",
	"223": "event_snapshots_active",
	"225": "periodic_snapshots_active",
}

func (s *go2rtcPairingStore) SaveCharacteristic(name, charType string, value bool) error {
	key, ok := characteristicConfigKeys[charType]
	if !ok {
		return nil
	}
	return app.PatchConfig([]string{"homekit", name, key}, value)
}

// go2rtcLiveStreamHandler implements hksv.LiveStreamHandler
type go2rtcLiveStreamHandler struct {
	mu            sync.Mutex
	consumers     map[string]*homekit.Consumer
	lastSessionID string
}

func (h *go2rtcLiveStreamHandler) SetupEndpoints(conn net.Conn, offer *camera.SetupEndpointsRequest) (any, error) {
	consumer := homekit.NewConsumer(conn, srtp.Server)
	consumer.SetOffer(offer)

	old := h.setConsumer(offer.SessionID, consumer)
	if old != nil && old != consumer {
		_ = old.Stop()
	}

	answer := consumer.GetAnswer()
	v, err := tlv8.MarshalBase64(answer)
	if err != nil {
		return nil, err
	}
	return v, nil
}

func (h *go2rtcLiveStreamHandler) GetEndpointsResponse() any {
	consumer := h.latestConsumer()
	if consumer == nil {
		return nil
	}
	answer := consumer.GetAnswer()
	v, _ := tlv8.MarshalBase64(answer)
	return v
}

func (h *go2rtcLiveStreamHandler) StartStream(streamName string, conf *camera.SelectedStreamConfiguration, connTracker hksv.ConnTracker) error {
	sessionID := conf.Control.SessionID
	consumer := h.getConsumer(sessionID)

	if consumer == nil {
		return errors.New("no consumer")
	}

	if !consumer.SetConfig(conf) {
		return errors.New("wrong config")
	}

	start := time.Now()
	consumer.OnFirstVideoPacket = func() {
		log.Debug().Str("stream", streamName).Dur("elapsed", time.Since(start)).Msg("[hksv] first live video packet sent")
	}
	consumer.OnFirstVideoKeyframe = func() {
		log.Debug().Str("stream", streamName).Dur("elapsed", time.Since(start)).Msg("[hksv] first live video keyframe sent")
	}
	connTracker.AddConn(consumer)

	stream := streams.Get(streamName)
	if stream == nil {
		connTracker.DelConn(consumer)
		return errors.New("stream not found: " + streamName)
	}
	if err := stream.AddConsumer(consumer); err != nil {
		connTracker.DelConn(consumer)
		return err
	}

	go func() {
		_, _ = consumer.WriteTo(nil)
		stream.RemoveConsumer(consumer)
		connTracker.DelConn(consumer)
		h.removeConsumer(sessionID, consumer)
	}()

	return nil
}

func (h *go2rtcLiveStreamHandler) StopStream(sessionID string, connTracker hksv.ConnTracker) error {
	consumer := h.getConsumer(sessionID)

	if consumer != nil {
		_ = consumer.Stop()
		h.removeConsumer(sessionID, consumer)
	}
	return nil
}

func (h *go2rtcLiveStreamHandler) setConsumer(sessionID string, consumer *homekit.Consumer) *homekit.Consumer {
	h.mu.Lock()
	defer h.mu.Unlock()

	if h.consumers == nil {
		h.consumers = map[string]*homekit.Consumer{}
	}

	old := h.consumers[sessionID]
	h.consumers[sessionID] = consumer
	h.lastSessionID = sessionID
	return old
}

func (h *go2rtcLiveStreamHandler) getConsumer(sessionID string) *homekit.Consumer {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.consumers[sessionID]
}

func (h *go2rtcLiveStreamHandler) latestConsumer() *homekit.Consumer {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.consumers[h.lastSessionID]
}

func (h *go2rtcLiveStreamHandler) removeConsumer(sessionID string, consumer *homekit.Consumer) {
	h.mu.Lock()
	defer h.mu.Unlock()

	if h.consumers[sessionID] == consumer {
		delete(h.consumers, sessionID)
		if h.lastSessionID == sessionID {
			h.lastSessionID = ""
			for id := range h.consumers {
				h.lastSessionID = id
				break
			}
		}
	}
}

func streamHandler(rawURL string) (core.Producer, error) {
	if srtp.Server == nil {
		return nil, errors.New("homekit: can't work without SRTP server")
	}

	rawURL, rawQuery, _ := strings.Cut(rawURL, "#")
	client, err := homekit.Dial(rawURL, srtp.Server)
	if client != nil && rawQuery != "" {
		query := streams.ParseQuery(rawQuery)
		client.MaxWidth = core.Atoi(query.Get("maxwidth"))
		client.MaxHeight = core.Atoi(query.Get("maxheight"))
		client.Bitrate = parseBitrate(query.Get("bitrate"))
	}

	return client, err
}

func resolve(host string) *hksv.Server {
	if len(hosts) == 1 {
		for _, srv := range hosts {
			return srv
		}
	}
	if srv, ok := hosts[host]; ok {
		return srv
	}
	return nil
}

func hapHandler(w http.ResponseWriter, r *http.Request) {
	srv := resolve(r.Host)
	if srv == nil {
		log.Error().Msg("[homekit] unknown host: " + r.Host)
		return
	}
	srv.Handle(w, r)
}

func findHomeKitURL(sources []string) string {
	if len(sources) == 0 {
		return ""
	}

	url := sources[0]
	if strings.HasPrefix(url, "homekit") {
		return url
	}

	if strings.HasPrefix(url, "hass") {
		location, _ := streams.Location(url)
		if strings.HasPrefix(location, "homekit") {
			return location
		}
	}

	return ""
}

var motionTokens map[string]string

func apiMotion(w http.ResponseWriter, r *http.Request) {
	id := r.URL.Query().Get("id")
	token := motionTokens[id]
	if token == "" || subtle.ConstantTimeCompare([]byte(token), []byte(r.Header.Get("X-Go2rtc-Motion-Token"))) != 1 {
		http.Error(w, "motion authentication required", http.StatusUnauthorized)
		return
	}
	srv := servers[id]
	if srv == nil {
		http.Error(w, "server not found: "+id, http.StatusNotFound)
		return
	}
	switch r.Method {
	case "GET":
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id":     id,
			"motion": srv.MotionDetected(),
		})
	case "POST":
		srv.SetMotionDetected(true)
	case "DELETE":
		srv.SetMotionDetected(false)
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func apiDoorbell(w http.ResponseWriter, r *http.Request) {
	if r.Method != "POST" {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	id := r.URL.Query().Get("id")
	srv := servers[id]
	if srv == nil {
		http.Error(w, "server not found: "+id, http.StatusNotFound)
		return
	}
	srv.TriggerDoorbell()
}

func parseBitrate(s string) int {
	n := len(s)
	if n == 0 {
		return 0
	}

	var k int
	switch n--; s[n] {
	case 'K':
		k = 1024
		s = s[:n]
	case 'M':
		k = 1024 * 1024
		s = s[:n]
	default:
		k = 1
	}

	return k * core.Atoi(s)
}
