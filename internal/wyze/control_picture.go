package wyze

import (
	"net/http"

	"github.com/AlexxIT/go2rtc/internal/api"
	"github.com/AlexxIT/go2rtc/pkg/wyze"
)

// pictureController has the picture, sound and light settings.
type pictureController interface {
	SetTimeWatermark(on bool) error
	SetLogoWatermark(on bool) error
	SetRecordSound(on bool) error
	SetSoundDetection(on bool) error
	SetMotionSensitivity(percent int) error
	SetSoundSensitivity(percent int) error
	GetLight() (*wyze.LightInfo, error)
	SetLight(info wyze.LightInfo) error
}

var pictureEndpoints = []controlSpec{
	{"time_watermark", "POST", handleSwitch(controller.SetTimeWatermark)},
	{"logo_watermark", "POST", handleSwitch(controller.SetLogoWatermark)},
	{"record_sound", "POST", handleSwitch(controller.SetRecordSound)},
	{"sound_detection", "POST", handleSwitch(controller.SetSoundDetection)},
	{"motion_sensitivity", "POST", handlePercent(controller.SetMotionSensitivity)},
	{"sound_sensitivity", "POST", handlePercent(controller.SetSoundSensitivity)},
	{"light", "*", handleLight},
}

// handleSwitch serves a setting that takes {"on": bool}.
func handleSwitch(set func(controller, bool) error) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctrl, ok := controlPreamble(w, r)
		if !ok {
			return
		}
		if on, ok := decodeOn(w, r); ok {
			runControl(w, set(ctrl, on))
		}
	}
}

// handlePercent serves a setting that takes {"value": 1 to 100}.
func handlePercent(set func(controller, int) error) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctrl, ok := controlPreamble(w, r)
		if !ok {
			return
		}
		if v, ok := decodeValue(w, r, 100); ok {
			runControl(w, set(ctrl, v))
		}
	}
}

// handleLight reads the camera's own light with GET and writes the keys of
// the body with POST: {"on": bool, "brightness": 1 to 100,
// "flash_with_siren": bool}.
func handleLight(w http.ResponseWriter, r *http.Request) {
	if r.Method == "GET" {
		ctrl, ok := getPreamble(w, r)
		if !ok {
			return
		}
		info, err := ctrl.GetLight()
		if err != nil {
			http.Error(w, err.Error(), errorStatus(err))
			return
		}
		api.ResponseJSON(w, info)
		return
	}
	ctrl, ok := controlPreamble(w, r)
	if !ok {
		return
	}
	var info wyze.LightInfo
	if !decodeBody(w, r, &info) {
		return
	}
	if info == (wyze.LightInfo{}) {
		http.Error(w, `"on", "brightness" or "flash_with_siren" required`, http.StatusBadRequest)
		return
	}
	if b := info.Brightness; b != nil && (*b < 1 || *b > 100) {
		http.Error(w, `"brightness" outside [1,100]`, http.StatusBadRequest)
		return
	}
	runControl(w, ctrl.SetLight(info))
}
