package wyze

import (
	"errors"
	"net/http"
	"strconv"

	"github.com/AlexxIT/go2rtc/internal/api"
	"github.com/AlexxIT/go2rtc/internal/streams"
	pkgwyze "github.com/AlexxIT/go2rtc/pkg/wyze"
)

const (
	maxPanStep  = 50
	maxTiltStep = 30
	maxPTZSpeed = 10
)

var errPTZStreamInactive = errors.New("active Wyze stream required")

type ptzController interface {
	Position() (pkgwyze.PTZPosition, error)
	PTZRelative(horizontal, vertical int16, speed uint8) error
}

type ptzLookup func(string) (ptzController, error)

func activePTZController(name string) (ptzController, error) {
	stream := streams.Get(name)
	if stream == nil {
		return nil, errPTZStreamInactive
	}
	for _, conn := range stream.ProducerConnections() {
		if producer, ok := conn.(*pkgwyze.Producer); ok {
			return producer, nil
		}
	}
	return nil, errPTZStreamInactive
}

func apiPosition(w http.ResponseWriter, r *http.Request) {
	handlePosition(w, r, activePTZController)
}

func handlePosition(w http.ResponseWriter, r *http.Request, lookup ptzLookup) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		http.Error(w, "GET required", http.StatusMethodNotAllowed)
		return
	}
	src := r.URL.Query().Get("src")
	if src == "" {
		http.Error(w, "src required", http.StatusBadRequest)
		return
	}
	controller, err := lookup(src)
	if err != nil {
		http.Error(w, err.Error(), http.StatusConflict)
		return
	}
	position, err := controller.Position()
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	api.ResponseJSON(w, map[string]any{
		"raw_field": position.RawField,
		"x":         position.X,
		"y":         position.Y,
	})
}

func apiPTZ(w http.ResponseWriter, r *http.Request) {
	handlePTZ(w, r, activePTZController)
}

func handlePTZ(w http.ResponseWriter, r *http.Request, lookup ptzLookup) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		http.Error(w, "POST required", http.StatusMethodNotAllowed)
		return
	}
	query := r.URL.Query()
	src := query.Get("src")
	if src == "" {
		http.Error(w, "src required", http.StatusBadRequest)
		return
	}
	horizontal, errH := strconv.Atoi(query.Get("horizontal"))
	vertical, errV := strconv.Atoi(query.Get("vertical"))
	speed, errS := strconv.Atoi(query.Get("speed"))
	if errH != nil || errV != nil || errS != nil ||
		horizontal < -maxPanStep || horizontal > maxPanStep ||
		vertical < -maxTiltStep || vertical > maxTiltStep ||
		speed < 1 || speed > maxPTZSpeed {
		http.Error(w, "invalid bounded PTZ movement", http.StatusBadRequest)
		return
	}
	if horizontal == 0 && vertical == 0 {
		http.Error(w, "PTZ movement cannot be zero", http.StatusBadRequest)
		return
	}
	controller, err := lookup(src)
	if err != nil {
		http.Error(w, err.Error(), http.StatusConflict)
		return
	}
	if err := controller.PTZRelative(int16(horizontal), int16(vertical), uint8(speed)); err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	api.ResponseJSON(w, map[string]any{
		"status":     "sent",
		"horizontal": horizontal,
		"vertical":   vertical,
		"speed":      speed,
	})
}
