package ufanet

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/AlexxIT/go2rtc/internal/api"
	"github.com/AlexxIT/go2rtc/internal/app"
	"github.com/AlexxIT/go2rtc/internal/streams"
	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/ufanet"
)

type cameraClient interface {
	Cameras(context.Context, bool) ([]ufanet.Camera, error)
	LiveURL(context.Context, string, int, ufanet.StreamProtocol) (string, error)
}

type account struct {
	client cameraClient
	ffmpeg bool
}

var aliasPattern = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_-]*$`)
var refPattern = regexp.MustCompile(`^[0-9a-f]{24}$`)

type configuredAccount struct {
	Contract string `yaml:"contract"`
	Password string `yaml:"password"`
	FFmpeg   bool   `yaml:"ffmpeg"`
}

func Init() {
	var config struct {
		Mod struct {
			Accounts map[string]configuredAccount `yaml:"accounts"`
		} `yaml:"ufanet"`
	}
	app.LoadConfig(&config)
	register(config.Mod.Accounts)
}

func register(config map[string]configuredAccount) {
	accounts := make(map[string]account, len(config))
	log := app.GetLogger("ufanet")
	for alias, item := range config {
		if !aliasPattern.MatchString(alias) || item.Contract == "" || item.Password == "" {
			log.Warn().Msg("Invalid Ufanet account configuration")
			continue
		}
		accounts[alias] = account{ufanet.New(item.Contract, item.Password), item.FFmpeg}
	}
	streams.HandleFunc("ufanet", func(source string) (core.Producer, error) {
		return dial(accounts, source)
	})
	api.HandleFunc("api/ufanet", func(w http.ResponseWriter, r *http.Request) {
		catalog(accounts, w, r)
	})
}

func dial(accounts map[string]account, source string) (core.Producer, error) {
	u, err := url.Parse(source)
	if err != nil || u.Scheme != "ufanet" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return nil, errors.New("invalid Ufanet source URL")
	}
	alias := u.Host
	path := strings.TrimPrefix(u.Path, "/")
	protocol := ufanet.HLS
	if base, ok := strings.CutSuffix(path, "/rtsp"); ok {
		path, protocol = base, ufanet.RTSP
	} else if base, ok := strings.CutSuffix(path, "/llhls"); ok {
		path, protocol = base, ufanet.LLHLS
	}
	ref, suffix, hasSuffix := strings.Cut(path, "/")
	if !refPattern.MatchString(ref) {
		return nil, errors.New("invalid Ufanet camera reference")
	}
	stream := 1
	if hasSuffix {
		if suffix != "2" && suffix != "3" {
			return nil, errors.New("invalid Ufanet stream number")
		}
		stream, _ = strconv.Atoi(suffix)
	}
	item, ok := accounts[alias]
	if !ok {
		return nil, errors.New("Ufanet account is not configured")
	}
	if protocol == ufanet.LLHLS && !item.ffmpeg {
		return nil, errors.New("Ufanet LL-HLS requires ffmpeg for this account")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	location, err := item.client.LiveURL(ctx, ref, stream, protocol)
	if err != nil {
		return nil, err
	}
	if item.ffmpeg && protocol != ufanet.RTSP {
		location = "ffmpeg:" + location + "#video=copy#audio=copy"
	}
	producer, err := streams.GetProducer(location)
	if err != nil {
		return nil, errors.New("unable to open the Ufanet live stream")
	}
	if setter, ok := producer.(interface{ SetURL(string) }); ok {
		setter.SetURL(source)
	}
	return producer, nil
}

func cameraSource(alias string, cam ufanet.Camera, stream int, protocol ufanet.StreamProtocol) *api.Source {
	source := url.URL{Scheme: "ufanet", Host: alias, Path: "/" + cam.Ref}
	id := "ufanet_" + alias + "_" + cam.Ref
	index := strconv.Itoa(stream)
	if stream > 1 {
		source.Path += "/" + index
		id += "_v" + index
	}
	if protocol != ufanet.HLS {
		source.Path += "/" + string(protocol)
		id += "_" + string(protocol)
	}
	label := strings.ToUpper(string(protocol))
	if protocol == ufanet.LLHLS {
		label = "LL-HLS"
	}
	return &api.Source{
		ID: id, Name: cam.Name, Location: cam.Location,
		Info: alias + " / " + cam.Kind + " / " + label + " v" + index,
		URL:  source.String(),
	}
}

func catalog(accounts map[string]account, w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	var aliases []string
	if alias := r.URL.Query().Get("account"); alias != "" {
		if _, ok := accounts[alias]; !ok {
			http.Error(w, "Ufanet account is not configured", http.StatusNotFound)
			return
		}
		aliases = []string{alias}
	} else {
		for alias := range accounts {
			aliases = append(aliases, alias)
		}
		slices.Sort(aliases)
	}

	ctx, cancel := context.WithTimeout(r.Context(), 45*time.Second)
	defer cancel()
	var sources []*api.Source
	for _, alias := range aliases {
		item := accounts[alias]
		cameras, err := item.client.Cameras(ctx, true)
		if err != nil {
			http.Error(w, "unable to list Ufanet cameras for "+alias, http.StatusBadGateway)
			return
		}
		for _, cam := range cameras {
			for stream := 1; stream <= cam.Streams; stream++ {
				sources = append(sources, cameraSource(alias, cam, stream, ufanet.HLS))
				if stream == 1 && cam.LLHLS {
					if item.ffmpeg {
						sources = append(sources, cameraSource(alias, cam, stream, ufanet.LLHLS))
					}
				} else {
					sources = append(sources, cameraSource(alias, cam, stream, ufanet.RTSP))
				}
			}
		}
	}
	api.ResponseSources(w, sources)
}
