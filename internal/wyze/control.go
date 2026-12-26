package wyze

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/AlexxIT/go2rtc/internal/api"
	"github.com/AlexxIT/go2rtc/internal/streams"
	"github.com/AlexxIT/go2rtc/pkg/probe"
	"github.com/AlexxIT/go2rtc/pkg/wyze"
)

// controller is the subset of *wyze.Producer the control endpoints drive.
// Declared as an interface so handlers are testable with a fake.
type controller interface {
	SetSpotlight(on bool) error
	SetIRLED(mode byte) error
	SetNightVision(mode byte) error
	SetSiren(on bool) error
	SetHorizontalFlip(on bool) error
	SetVerticalFlip(on bool) error
	TakePhoto() error
	RotateByAction(dir, speed byte) error
	RotateByDegree(h, v int16, s byte) error
	SetPTZPosition(v byte, h uint16) error
	GetIRGroups() (*wyze.IRGroups, error)
	SetIRGroups(far, near bool) error
	GetNightTrigger() (byte, error)
	SetNightTrigger(v byte) error
	ResetRotation() error
	GetPTZPosition() (byte, uint16, error)
	SetCruise(on bool) error
	GetCruisePoints() ([]wyze.CruisePoint, error)
	SetCruisePoints(points []wyze.CruisePoint) error
	SetMotionTracking(on bool) error
	SetStatusLight(on bool) error
	SetMotionDetection(on bool) error
	SetMotionTagging(on bool) error
	SetBitrate(kbps int) error
	SetFPS(fps int) error
	GetParams(ids []byte) (json.RawMessage, error)
	GetVideoParam() (*wyze.VideoParam, error)
	pictureController
}

type controlSpec struct {
	name    string
	method  string
	handler http.HandlerFunc
}

var controlEndpoints = []controlSpec{
	{"spotlight", "POST", handlePOSTSpotlight},
	{"ir_led", "POST", handlePOSTIRLED},
	{"ir_groups", "*", handleIRGroups},
	{"night_vision", "POST", handlePOSTNightVision},
	{"night_trigger", "*", handleNightTrigger},
	{"siren", "POST", handlePOSTSiren},
	{"hor_flip", "POST", handlePOSTHFlip},
	{"ver_flip", "POST", handlePOSTVFlip},
	{"take_photo", "POST", handlePOSTTakePhoto},
	{"rotate_action", "POST", handlePOSTRotateAction},
	{"rotate_degree", "POST", handlePOSTRotateDegree},
	{"ptz_position", "POST", handlePOSTPTZPosition},
	{"reset_rotation", "POST", handlePOSTResetRotation},
	{"ptz_state", "GET", handleGETPTZState},
	{"pan_cruise", "POST", handlePOSTPanCruise},
	{"cruise_points", "*", handleCruisePoints},
	{"motion_tracking", "POST", handlePOSTMotionTracking},
	{"status_light", "POST", handlePOSTStatusLight},
	{"motion_detection", "POST", handlePOSTMotionDetection},
	{"motion_tagging", "POST", handlePOSTMotionTagging},
	{"bitrate", "POST", handlePOSTBitrate},
	{"fps", "POST", handlePOSTFPS},
	{"params", "GET", handleGETParams},
	{"video_param", "GET", handleGETVideoParam},
}

func registerControlEndpoints() {
	for _, spec := range slices.Concat(controlEndpoints, pictureEndpoints) {
		api.HandleFunc("api/wyze/"+spec.name, withWake(spec.method, spec.handler))
	}
}

// wakeLinger is how long a woken camera stays connected after the command.
// SendControl does not wait for a reply, so the session must outlive the
// write; calls inside this window reuse the same session.
var wakeLinger = 15 * time.Second

// withWake adds the "wake" query option. wake=control opens a commands-only
// session when no viewer holds one (openControl). Any other value holds the
// stream open with a short-lived consumer, so go2rtc dials the camera's video.
func withWake(method string, h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if (method == "*" || r.Method == method) && wakeRequested(r) {
			wake := wakeCamera
			if r.URL.Query().Get("wake") == "control" {
				wake = openControl
			}
			release, err := wake(r.URL.Query().Get("src"))
			if err != nil {
				http.Error(w, err.Error(), http.StatusNotFound)
				return
			}
			defer release()
		}
		h(w, r)
	}
}

func wakeRequested(r *http.Request) bool {
	switch r.URL.Query().Get("wake") {
	case "", "0", "false":
		return false
	}
	return true
}

// wakeCamera attaches a probe consumer to the stream. The consumer is added
// even when a viewer is present, so the session stays up if the viewer leaves
// during the command. The returned func removes it after wakeLinger.
func wakeCamera(src string) (func(), error) {
	stream := streams.Get(src)
	if stream == nil {
		return nil, fmt.Errorf("wyze camera stream %q not found", src)
	}
	cons := probe.Create("wyze_wake", url.Values{"video": {""}})
	if err := stream.AddConsumer(cons); err != nil {
		return nil, fmt.Errorf("wyze camera %q wake: %w", src, err)
	}
	return func() {
		time.AfterFunc(wakeLinger, func() { stream.RemoveConsumer(cons) })
	}, nil
}

// findWyzeController locates the live wyze camera producer for a stream. The
// error text mentions "camera" so the bridge can map it to "camera offline".
func findWyzeController(src string) (controller, error) {
	stream := streams.Get(src)
	if stream == nil {
		return nil, fmt.Errorf("wyze camera stream %q not found", src)
	}
	if c := liveController(stream); c != nil {
		return c, nil
	}
	if c := sessionController(src); c != nil {
		return c, nil
	}
	return nil, fmt.Errorf("stream %q has no active wyze camera", src)
}

func controlPreamble(w http.ResponseWriter, r *http.Request) (controller, bool) {
	if r.Method != "POST" {
		w.Header().Set("Allow", "POST")
		http.Error(w, "POST required", http.StatusMethodNotAllowed)
		return nil, false
	}
	ctrl, err := findWyzeController(r.URL.Query().Get("src"))
	if err != nil {
		http.Error(w, err.Error(), http.StatusNotFound)
		return nil, false
	}
	return ctrl, true
}

// decodeBody reads the JSON request body into v. Empty bodies are allowed.
func decodeBody(w http.ResponseWriter, r *http.Request, v any) bool {
	if r.Body == nil || r.ContentLength == 0 {
		return true
	}
	if err := json.NewDecoder(r.Body).Decode(v); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return false
	}
	return true
}

// runControl maps the camera command outcome onto HTTP status.
func runControl(w http.ResponseWriter, err error) {
	if err != nil {
		http.Error(w, err.Error(), errorStatus(err))
		return
	}
	w.WriteHeader(http.StatusOK)
}

func errorStatus(err error) int {
	if errors.Is(err, wyze.ErrNotSupported) {
		return http.StatusNotImplemented
	}
	return http.StatusBadGateway
}

func getPreamble(w http.ResponseWriter, r *http.Request) (controller, bool) {
	if r.Method != "GET" {
		w.Header().Set("Allow", "GET")
		http.Error(w, "GET required", http.StatusMethodNotAllowed)
		return nil, false
	}
	ctrl, err := findWyzeController(r.URL.Query().Get("src"))
	if err != nil {
		http.Error(w, err.Error(), http.StatusNotFound)
		return nil, false
	}
	return ctrl, true
}

// decodeOn reads a {"on": bool} body. A missing key is a 400, so an empty
// body never turns a setting off.
func decodeOn(w http.ResponseWriter, r *http.Request) (bool, bool) {
	var body struct {
		On *bool `json:"on"`
	}
	if !decodeBody(w, r, &body) {
		return false, false
	}
	if body.On == nil {
		http.Error(w, `"on" required`, http.StatusBadRequest)
		return false, false
	}
	return *body.On, true
}

// decodeValue reads a {"value": int} body and checks it is in [1, max].
func decodeValue(w http.ResponseWriter, r *http.Request, max int) (int, bool) {
	var body struct {
		Value *int `json:"value"`
	}
	if !decodeBody(w, r, &body) {
		return 0, false
	}
	if body.Value == nil {
		http.Error(w, `"value" required`, http.StatusBadRequest)
		return 0, false
	}
	if v := *body.Value; v < 1 || v > max {
		http.Error(w, fmt.Sprintf(`"value" %d outside [1,%d]`, v, max), http.StatusBadRequest)
		return 0, false
	}
	return *body.Value, true
}

func handlePOSTSpotlight(w http.ResponseWriter, r *http.Request) {
	ctrl, ok := controlPreamble(w, r)
	if !ok {
		return
	}
	var body struct{ On bool }
	if !decodeBody(w, r, &body) {
		return
	}
	runControl(w, ctrl.SetSpotlight(body.On))
}

func handlePOSTIRLED(w http.ResponseWriter, r *http.Request) {
	ctrl, ok := controlPreamble(w, r)
	if !ok {
		return
	}
	var body struct{ Mode byte }
	if !decodeBody(w, r, &body) {
		return
	}
	runControl(w, ctrl.SetIRLED(body.Mode))
}

// handleIRGroups reads or switches the far and near IR LEDs:
// {"far":bool,"near":bool}. Both keys are required in a POST.
func handleIRGroups(w http.ResponseWriter, r *http.Request) {
	if r.Method == "GET" {
		ctrl, ok := getPreamble(w, r)
		if !ok {
			return
		}
		groups, err := ctrl.GetIRGroups()
		if err != nil {
			http.Error(w, err.Error(), errorStatus(err))
			return
		}
		api.ResponseJSON(w, groups)
		return
	}
	if r.Method != "POST" {
		w.Header().Set("Allow", "GET, POST")
		http.Error(w, "GET or POST required", http.StatusMethodNotAllowed)
		return
	}
	ctrl, ok := controlPreamble(w, r)
	if !ok {
		return
	}
	var body struct {
		Far  *bool `json:"far"`
		Near *bool `json:"near"`
	}
	if !decodeBody(w, r, &body) {
		return
	}
	if body.Far == nil || body.Near == nil {
		http.Error(w, `"far" and "near" required`, http.StatusBadRequest)
		return
	}
	runControl(w, ctrl.SetIRGroups(*body.Far, *body.Near))
}

func handlePOSTNightVision(w http.ResponseWriter, r *http.Request) {
	ctrl, ok := controlPreamble(w, r)
	if !ok {
		return
	}
	var body struct{ Mode byte }
	if !decodeBody(w, r, &body) {
		return
	}
	runControl(w, ctrl.SetNightVision(body.Mode))
}

// handleNightTrigger reads or selects when automatic night vision switches on:
// {"trigger":"dusk"} or {"trigger":"dark"}.
func handleNightTrigger(w http.ResponseWriter, r *http.Request) {
	type trigger struct {
		Trigger string `json:"trigger"`
	}
	if r.Method == "GET" {
		ctrl, ok := getPreamble(w, r)
		if !ok {
			return
		}
		v, err := ctrl.GetNightTrigger()
		if err != nil {
			http.Error(w, err.Error(), errorStatus(err))
			return
		}
		name := "dusk"
		if v == wyze.NightTriggerDark {
			name = "dark"
		}
		api.ResponseJSON(w, trigger{name})
		return
	}
	if r.Method != "POST" {
		w.Header().Set("Allow", "GET, POST")
		http.Error(w, "GET or POST required", http.StatusMethodNotAllowed)
		return
	}
	ctrl, ok := controlPreamble(w, r)
	if !ok {
		return
	}
	var body trigger
	if !decodeBody(w, r, &body) {
		return
	}
	switch body.Trigger {
	case "dusk":
		runControl(w, ctrl.SetNightTrigger(wyze.NightTriggerDusk))
	case "dark":
		runControl(w, ctrl.SetNightTrigger(wyze.NightTriggerDark))
	default:
		http.Error(w, `"trigger" is "dusk" or "dark"`, http.StatusBadRequest)
	}
}

func handlePOSTSiren(w http.ResponseWriter, r *http.Request) {
	ctrl, ok := controlPreamble(w, r)
	if !ok {
		return
	}
	var body struct{ On bool }
	if !decodeBody(w, r, &body) {
		return
	}
	runControl(w, ctrl.SetSiren(body.On))
}

func handlePOSTHFlip(w http.ResponseWriter, r *http.Request) {
	ctrl, ok := controlPreamble(w, r)
	if !ok {
		return
	}
	var body struct{ On bool }
	if !decodeBody(w, r, &body) {
		return
	}
	runControl(w, ctrl.SetHorizontalFlip(body.On))
}

func handlePOSTVFlip(w http.ResponseWriter, r *http.Request) {
	ctrl, ok := controlPreamble(w, r)
	if !ok {
		return
	}
	var body struct{ On bool }
	if !decodeBody(w, r, &body) {
		return
	}
	runControl(w, ctrl.SetVerticalFlip(body.On))
}

func handlePOSTTakePhoto(w http.ResponseWriter, r *http.Request) {
	ctrl, ok := controlPreamble(w, r)
	if !ok {
		return
	}
	runControl(w, ctrl.TakePhoto())
}

func handlePOSTRotateAction(w http.ResponseWriter, r *http.Request) {
	ctrl, ok := controlPreamble(w, r)
	if !ok {
		return
	}
	// "direction" is what the wyze-bridge client sends; "dir" kept as alias.
	var body struct {
		Direction byte `json:"direction"`
		Dir       byte `json:"dir"`
		Speed     byte `json:"speed"`
	}
	if !decodeBody(w, r, &body) {
		return
	}
	dir := body.Direction
	if dir == 0 {
		dir = body.Dir
	}
	runControl(w, ctrl.RotateByAction(dir, body.Speed))
}

func handlePOSTRotateDegree(w http.ResponseWriter, r *http.Request) {
	ctrl, ok := controlPreamble(w, r)
	if !ok {
		return
	}
	var body struct {
		H, V  int16
		Speed byte
	}
	if !decodeBody(w, r, &body) {
		return
	}
	runControl(w, ctrl.RotateByDegree(body.H, body.V, body.Speed))
}

func handlePOSTPTZPosition(w http.ResponseWriter, r *http.Request) {
	ctrl, ok := controlPreamble(w, r)
	if !ok {
		return
	}
	// Accept both the short "v"/"h" keys (wyze-bridge client) and the long form.
	var body struct {
		V          *byte   `json:"v"`
		H          *uint16 `json:"h"`
		Vertical   byte    `json:"vertical"`
		Horizontal uint16  `json:"horizontal"`
	}
	if !decodeBody(w, r, &body) {
		return
	}
	if body.V != nil {
		body.Vertical = *body.V
	}
	if body.H != nil {
		body.Horizontal = *body.H
	}
	runControl(w, ctrl.SetPTZPosition(body.Vertical, body.Horizontal))
}

func handlePOSTResetRotation(w http.ResponseWriter, r *http.Request) {
	ctrl, ok := controlPreamble(w, r)
	if !ok {
		return
	}
	runControl(w, ctrl.ResetRotation())
}

func handlePOSTPanCruise(w http.ResponseWriter, r *http.Request) {
	ctrl, ok := controlPreamble(w, r)
	if !ok {
		return
	}
	var body struct{ On bool }
	if !decodeBody(w, r, &body) {
		return
	}
	runControl(w, ctrl.SetCruise(body.On))
}

// handleCruisePoints reads the stored cruise points (GET) or replaces
// them (POST {"points":[{"vertical":v,"horizontal":h,"time":s}]}).
func handleCruisePoints(w http.ResponseWriter, r *http.Request) {
	if r.Method == "GET" {
		ctrl, ok := getPreamble(w, r)
		if !ok {
			return
		}
		points, err := ctrl.GetCruisePoints()
		if err != nil {
			http.Error(w, err.Error(), errorStatus(err))
			return
		}
		api.ResponseJSON(w, map[string]any{"points": points})
		return
	}
	if r.Method != "POST" {
		w.Header().Set("Allow", "GET, POST")
		http.Error(w, "GET or POST required", http.StatusMethodNotAllowed)
		return
	}
	ctrl, ok := controlPreamble(w, r)
	if !ok {
		return
	}
	var body struct {
		Points []wyze.CruisePoint `json:"points"`
	}
	if !decodeBody(w, r, &body) {
		return
	}
	runControl(w, ctrl.SetCruisePoints(body.Points))
}

func handlePOSTMotionTracking(w http.ResponseWriter, r *http.Request) {
	ctrl, ok := controlPreamble(w, r)
	if !ok {
		return
	}
	var body struct{ On bool }
	if !decodeBody(w, r, &body) {
		return
	}
	runControl(w, ctrl.SetMotionTracking(body.On))
}

func handlePOSTStatusLight(w http.ResponseWriter, r *http.Request) {
	ctrl, ok := controlPreamble(w, r)
	if !ok {
		return
	}
	if on, ok := decodeOn(w, r); ok {
		runControl(w, ctrl.SetStatusLight(on))
	}
}

func handlePOSTMotionDetection(w http.ResponseWriter, r *http.Request) {
	ctrl, ok := controlPreamble(w, r)
	if !ok {
		return
	}
	if on, ok := decodeOn(w, r); ok {
		runControl(w, ctrl.SetMotionDetection(on))
	}
}

func handlePOSTMotionTagging(w http.ResponseWriter, r *http.Request) {
	ctrl, ok := controlPreamble(w, r)
	if !ok {
		return
	}
	if on, ok := decodeOn(w, r); ok {
		runControl(w, ctrl.SetMotionTagging(on))
	}
}

func handlePOSTBitrate(w http.ResponseWriter, r *http.Request) {
	ctrl, ok := controlPreamble(w, r)
	if !ok {
		return
	}
	if v, ok := decodeValue(w, r, 0xFFFF); ok {
		runControl(w, ctrl.SetBitrate(v))
	}
}

func handlePOSTFPS(w http.ResponseWriter, r *http.Request) {
	ctrl, ok := controlPreamble(w, r)
	if !ok {
		return
	}
	if v, ok := decodeValue(w, r, 0xFF); ok {
		runControl(w, ctrl.SetFPS(v))
	}
}

// handleGETParams returns the camera's K10020 JSON, one key per id. The
// optional "ids" query value is a comma list; the default is
// wyze.DefaultParamIDs.
func handleGETParams(w http.ResponseWriter, r *http.Request) {
	ctrl, ok := getPreamble(w, r)
	if !ok {
		return
	}
	ids := wyze.DefaultParamIDs
	if s := r.URL.Query().Get("ids"); s != "" {
		var err error
		if ids, err = parseParamIDs(s); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
	}
	params, err := ctrl.GetParams(ids)
	if err != nil {
		http.Error(w, err.Error(), errorStatus(err))
		return
	}
	api.ResponseJSON(w, params)
}

func parseParamIDs(s string) ([]byte, error) {
	parts := strings.Split(s, ",")
	if len(parts) > 0xFF {
		return nil, fmt.Errorf("ids: %d values, max 255", len(parts))
	}
	ids := make([]byte, 0, len(parts))
	for _, part := range parts {
		id, err := strconv.ParseUint(strings.TrimSpace(part), 10, 8)
		if err != nil || id == 0 {
			return nil, fmt.Errorf("ids: %q is not in [1,255]", part)
		}
		ids = append(ids, byte(id))
	}
	return ids, nil
}

// handleGETVideoParam returns the K10050 values: bitrate, res, fps, hor_flip,
// ver_flip. Firmware that omits bitrate and resolution from K10020 has them here.
func handleGETVideoParam(w http.ResponseWriter, r *http.Request) {
	ctrl, ok := getPreamble(w, r)
	if !ok {
		return
	}
	vp, err := ctrl.GetVideoParam()
	if err != nil {
		http.Error(w, err.Error(), errorStatus(err))
		return
	}
	api.ResponseJSON(w, vp)
}

// handleGETPTZState reports the motor's current absolute position:
// {"vertical":0-40,"horizontal":0-350}. Read-only, so allowed in read-only mode.
func handleGETPTZState(w http.ResponseWriter, r *http.Request) {
	ctrl, ok := getPreamble(w, r)
	if !ok {
		return
	}
	v, h, err := ctrl.GetPTZPosition()
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	api.ResponseJSON(w, map[string]any{"vertical": v, "horizontal": h})
}
