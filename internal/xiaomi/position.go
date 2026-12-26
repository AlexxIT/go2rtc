package xiaomi

import (
	"context"
	"errors"
	"net/http"
	"strconv"

	"github.com/AlexxIT/go2rtc/internal/api"
	"github.com/AlexxIT/go2rtc/internal/streams"
)

// apiPosition:
//
//	GET  /api/xiaomi/motor/position?src=<stream>                   -> {"angle":51,"elevation":50}
//	POST /api/xiaomi/motor/position?src=<stream>&angle=&elevation= turn there (1 to 101)
//
// Like the motor API it starts an idle stream and keeps it streams.MotorHold.
func apiPosition(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	stream := streams.Get(query.Get("src"))
	if stream == nil {
		http.Error(w, "stream not found", http.StatusNotFound)
		return
	}

	switch r.Method {
	case "GET":
		angle, elevation, err := stream.Position(streams.MotorHold)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		api.ResponseJSON(w, map[string]int{"angle": angle, "elevation": elevation})
	case "POST":
		angle, err1 := strconv.Atoi(query.Get("angle"))
		elevation, err2 := strconv.Atoi(query.Get("elevation"))
		if err1 != nil || err2 != nil {
			http.Error(w, "angle and elevation must be numbers", http.StatusBadRequest)
			return
		}
		if err := stream.MoveTo(angle, elevation, streams.MotorHold); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
		}
	default:
		http.Error(w, "GET or POST", http.StatusMethodNotAllowed)
	}
}

// apiCalibrate: POST /api/xiaomi/motor/calibrate?src=<stream>
func apiCalibrate(w http.ResponseWriter, r *http.Request) {
	if r.Method != "POST" {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	stream := streams.Get(r.URL.Query().Get("src"))
	if stream == nil {
		http.Error(w, "stream not found", http.StatusNotFound)
		return
	}
	if err := stream.Calibrate(streams.MotorHold); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
	}
}

// apiPresets:
//
//	GET    /api/xiaomi/motor/presets?src=<stream>         -> {"door":[12,50]}
//	PUT    /api/xiaomi/motor/presets?src=<stream>&name=   store where the camera points now
//	POST   /api/xiaomi/motor/presets?src=<stream>&name=   turn to the preset
//	DELETE /api/xiaomi/motor/presets?src=<stream>&name=   delete it
func apiPresets(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	src, name := query.Get("src"), query.Get("name")
	if streams.Get(src) == nil {
		http.Error(w, "stream not found", http.StatusNotFound)
		return
	}

	var err error
	switch r.Method {
	case "GET":
		api.ResponseJSON(w, streams.Presets(src))
		return
	case "PUT":
		var pos []int
		if pos, err = streams.SavePreset(src, name, streams.MotorHold); err == nil {
			api.ResponseJSON(w, pos)
			return
		}
	case "POST":
		err = streams.GotoPreset(src, name, streams.MotorHold)
	case "DELETE":
		err = streams.RemovePreset(src, name)
	default:
		http.Error(w, "GET, PUT, POST or DELETE", http.StatusMethodNotAllowed)
		return
	}
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
	}
}

func apiCenter(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	stream := streams.Get(r.URL.Query().Get("src"))
	if stream == nil {
		http.Error(w, "stream not found", http.StatusNotFound)
		return
	}
	err := stream.WithMotor(streams.MotorHold, func(m streams.Motorer) error {
		return centerMotor(r.Context(), m)
	})
	if errors.Is(err, errCenterUnsupported) {
		http.Error(w, err.Error(), http.StatusNotImplemented)
	} else if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
	}
}

var errCenterUnsupported = errors.New("auto-center requires a source with position control")

// centerMotor runs under the stream's existing motor session lock.
func centerMotor(ctx context.Context, m streams.Motorer) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if p, ok := m.(interface {
		SupportsCenter() bool
		Center(context.Context) error
	}); ok && p.SupportsCenter() {
		// Native errors must not trigger another movement through the step path.
		return p.Center(ctx)
	}
	if p, ok := m.(streams.Positioner); ok {
		return p.MoveTo(50, 50)
	}
	return errCenterUnsupported
}
