package streams

import (
	"errors"
	"maps"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/AlexxIT/go2rtc/internal/app"
)

// Positioner is a motor source that knows where it points and can turn to a
// position: both on the camera's own scale.
type Positioner interface {
	Motorer
	Position() (angle, elevation int, err error)
	MoveTo(angle, elevation int) error
}

// Calibrator is a motor source that can recalibrate its end stops.
type Calibrator interface {
	Calibrate() error
}

// Presets are named positions per stream, kept in the config:
//
//	ptz_presets:
//	  living_room:
//	    door: [12, 50]
var (
	presets   map[string]map[string][]int
	presetsMu sync.Mutex
)

func initPresets() {
	var cfg struct {
		Presets map[string]map[string][]int `yaml:"ptz_presets"`
	}
	app.LoadConfig(&cfg)
	presets = cfg.Presets
}

var errNoPosition = errors.New("streams: source can't report its position")

// Position asks the camera behind the stream where it points.
func (s *Stream) Position(hold time.Duration) (angle, elevation int, err error) {
	err = s.WithMotor(hold, func(m Motorer) error {
		p, ok := m.(Positioner)
		if !ok {
			return errNoPosition
		}
		angle, elevation, err = p.Position()
		return err
	})
	return
}

// MoveTo turns the camera behind the stream to a position.
func (s *Stream) MoveTo(angle, elevation int, hold time.Duration) error {
	return s.WithMotor(hold, func(m Motorer) error {
		p, ok := m.(Positioner)
		if !ok {
			return errNoPosition
		}
		return p.MoveTo(angle, elevation)
	})
}

// Calibrate recalibrates the camera behind the stream.
func (s *Stream) Calibrate(hold time.Duration) error {
	return s.WithMotor(hold, func(m Motorer) error {
		c, ok := m.(Calibrator)
		if !ok {
			return errors.New("streams: source can't calibrate")
		}
		return c.Calibrate()
	})
}

// Presets returns a copy of the stream's presets.
func Presets(name string) map[string][]int {
	presetsMu.Lock()
	defer presetsMu.Unlock()
	return maps.Clone(presets[name])
}

// SavePreset stores where the camera points now as preset.
func SavePreset(name, preset string, hold time.Duration) ([]int, error) {
	if err := checkPresetName(preset); err != nil {
		return nil, err
	}
	stream := Get(name)
	if stream == nil {
		return nil, errors.New("streams: stream not found")
	}
	angle, elevation, err := stream.Position(hold)
	if err != nil {
		return nil, err
	}
	pos := []int{angle, elevation}

	presetsMu.Lock()
	defer presetsMu.Unlock()
	if presets == nil {
		presets = map[string]map[string][]int{}
	}
	if presets[name] == nil {
		presets[name] = map[string][]int{}
	}
	presets[name][preset] = pos
	return pos, savePresets(name)
}

// checkPresetName keeps names plain text: the config is loaded with ${VAR}
// expansion, so a name like ${SECRET} would come back as the secret's value.
func checkPresetName(name string) error {
	if name == "" || len(name) > 64 || strings.ContainsAny(name, "${}") ||
		strings.ContainsFunc(name, unicode.IsControl) {
		return errors.New("streams: preset name must be 1 to 64 characters, without $ { } or control characters")
	}
	return nil
}

// GotoPreset turns the camera to a stored preset.
func GotoPreset(name, preset string, hold time.Duration) error {
	stream := Get(name)
	if stream == nil {
		return errors.New("streams: stream not found")
	}
	presetsMu.Lock()
	pos, ok := presets[name][preset]
	presetsMu.Unlock()
	if !ok || len(pos) != 2 {
		return errors.New("streams: preset not found")
	}
	return stream.MoveTo(pos[0], pos[1], hold)
}

// RemovePreset deletes a stored preset.
func RemovePreset(name, preset string) error {
	presetsMu.Lock()
	defer presetsMu.Unlock()
	if _, ok := presets[name][preset]; !ok {
		return errors.New("streams: preset not found")
	}
	delete(presets[name], preset)
	return savePresets(name)
}

// savePresets writes one stream's presets: the config patcher creates a missing
// section only for a two-level path.
func savePresets(name string) error {
	var value any // nil deletes the key
	if len(presets[name]) > 0 {
		value = presets[name]
	}
	return app.PatchConfig([]string{"ptz_presets", name}, value)
}
