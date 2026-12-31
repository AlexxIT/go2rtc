package unifi

import (
	"net/http"
	"net/url"
	"strings"

	"github.com/AlexxIT/go2rtc/internal/api"
	"github.com/AlexxIT/go2rtc/internal/streams"
	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/unifi"
)

func Init() {
	streams.HandleFunc("unifi", func(source string) (core.Producer, error) {
		return unifi.Dial(source)
	})

	api.HandleFunc("api/unifi", apiUnifi)
}

func apiUnifi(w http.ResponseWriter, r *http.Request) {
	if r.Method != "GET" && r.Method != "POST" {
		http.Error(w, "", http.StatusMethodNotAllowed)
		return
	}

	rawHost := r.FormValue("host")
	apiKey := strings.TrimSpace(r.FormValue("api_key"))
	if rawHost == "" || apiKey == "" {
		http.Error(w, "host and api_key are required", http.StatusBadRequest)
		return
	}

	cameras, host, err := unifi.GetCameras(r.Context(), rawHost, apiKey)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	query := url.Values{"api_key": {apiKey}}.Encode()

	var items []*api.Source
	var hasInfo bool
	for _, cam := range cameras {
		if !cam.FeatureFlags.HasSpeaker || cam.ID == "" {
			continue
		}

		name := strings.TrimSpace(cam.Name)
		if name == "" {
			name = cam.ID
		}
		info := strings.TrimSpace(cam.Type)
		if state := strings.TrimSpace(cam.State); state != "" && !strings.EqualFold(state, "CONNECTED") {
			if info != "" {
				info += " (" + state + ")"
			} else {
				info = state
			}
		}
		if info != "" {
			hasInfo = true
		}

		items = append(items, &api.Source{
			Name: name,
			Info: info,
			URL:  "unifi://" + host + "/" + url.PathEscape(cam.ID) + "?" + query,
		})
	}
	if hasInfo {
		for _, item := range items {
			if item.Info == "" {
				item.Info = "-"
			}
		}
	}

	api.ResponseSources(w, items)
}
