package roborock

import (
	"fmt"
	"net/http"
	"net/url"
	"sync"

	"github.com/AlexxIT/go2rtc/internal/api"
	"github.com/AlexxIT/go2rtc/internal/streams"
	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/roborock"
)

func Init() {
	streams.HandleFunc("roborock", func(source string) (core.Producer, error) {
		return roborock.Dial(freshSource(source))
	})

	api.HandleFunc("api/roborock", apiHandle)
}

// Refresh - optional hook, reloads Auth from an external storage (ex. Home
// Assistant config), because Roborock tokens change after each new login
var Refresh func()

var refreshMu sync.Mutex

// freshSource - replace outdated tokens in the roborock link with the current
// tokens of the same account
func freshSource(source string) string {
	refreshMu.Lock()
	defer refreshMu.Unlock()

	if Refresh != nil {
		Refresh()
	}

	if Auth.UserData == nil {
		return source
	}

	u, err := url.Parse(source)
	if err != nil {
		return source
	}

	iot := &Auth.UserData.IoT
	query := u.Query()

	// only for the same account and only if we have both tokens
	if query.Get("u") != iot.User || iot.Pass == "" || iot.Domain == "" {
		return source
	}

	// keep the link as is if tokens were not changed
	if query.Get("s") == iot.Pass && query.Get("k") == iot.Domain {
		return source
	}

	query.Set("s", iot.Pass)
	query.Set("k", iot.Domain)
	u.RawQuery = query.Encode()
	return u.String()
}

var Auth struct {
	UserData *roborock.UserInfo `json:"user_data"`
	BaseURL  string             `json:"base_url"`
}

func apiHandle(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case "GET":
		if Auth.UserData == nil {
			http.Error(w, "no auth", http.StatusNotFound)
			return
		}

	case "POST":
		if err := r.ParseMultipartForm(1024); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}

		username := r.Form.Get("username")
		password := r.Form.Get("password")
		if username == "" || password == "" {
			http.Error(w, "empty username or password", http.StatusBadRequest)
			return
		}

		base, err := roborock.GetBaseURL(username)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}

		ui, err := roborock.Login(base, username, password)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}

		Auth.BaseURL = base
		Auth.UserData = ui

	default:
		http.Error(w, "", http.StatusMethodNotAllowed)
		return
	}

	homeID, err := roborock.GetHomeID(Auth.BaseURL, Auth.UserData.Token)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	devices, err := roborock.GetDevices(Auth.UserData, homeID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	var items []*api.Source

	for _, device := range devices {
		source := fmt.Sprintf(
			"roborock://%s?u=%s&s=%s&k=%s&did=%s&key=%s&pin=",
			Auth.UserData.IoT.URL.MQTT[6:],
			Auth.UserData.IoT.User, Auth.UserData.IoT.Pass, Auth.UserData.IoT.Domain,
			device.DID, device.Key,
		)
		items = append(items, &api.Source{Name: device.Name, URL: source})
	}

	api.ResponseSources(w, items)
}
