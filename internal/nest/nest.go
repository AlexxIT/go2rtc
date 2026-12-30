package nest

import (
	"errors"
	"net/http"
	"os"
	"strings"

	"github.com/AlexxIT/go2rtc/internal/api"
	"github.com/AlexxIT/go2rtc/internal/app"
	"github.com/AlexxIT/go2rtc/internal/streams"
	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/nest"
)

func Init() {
	var config struct {
		Nest struct {
			Local map[string]struct {
				nest.Local `yaml:",inline"`
				TokenFile  string `yaml:"token_file"`
			} `yaml:"local"`
		} `yaml:"nest"`
	}
	app.LoadConfig(&config)

	streams.HandleFunc("nest", func(source string) (core.Producer, error) {
		if name, ok := strings.CutPrefix(source, "nest:local/"); ok {
			camera, exists := config.Nest.Local[name]
			if !exists || camera.TokenFile == "" {
				return nil, errors.New("nest: unknown local camera")
			}
			return camera.Dial(func() (string, error) {
				data, err := os.ReadFile(camera.TokenFile)
				return strings.TrimSpace(string(data)), err
			})
		}
		return nest.Dial(source)
	})

	api.HandleFunc("api/nest", apiNest)
}

func apiNest(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	cliendID := query.Get("client_id")
	cliendSecret := query.Get("client_secret")
	refreshToken := query.Get("refresh_token")
	projectID := query.Get("project_id")

	nestAPI, err := nest.NewAPI(cliendID, cliendSecret, refreshToken)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	devices, err := nestAPI.GetDevices(projectID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	var items []*api.Source

	for _, device := range devices {
		query.Set("device_id", device.DeviceID)
		query.Set("protocols", strings.Join(device.Protocols, ","))

		items = append(items, &api.Source{
			Name: device.Name, URL: "nest:?" + query.Encode(),
		})
	}

	api.ResponseSources(w, items)
}
