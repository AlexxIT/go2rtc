package app

import (
	"flag"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"runtime"
	"runtime/debug"
	"sync"
)

var (
	Version    string
	Modules    []string
	UserAgent  string
	ConfigPath string
	Output     string
	info       = make(map[string]any)
	infoMu     sync.Mutex
)

// SetInfo adds a value to the /api response. The API server can already accept
// requests while other modules are starting.
func SetInfo(key string, value any) {
	infoMu.Lock()
	info[key] = value
	infoMu.Unlock()
}

// GetInfo returns a copy, so the caller can change it.
func GetInfo() map[string]any {
	infoMu.Lock()
	defer infoMu.Unlock()
	return maps.Clone(info)
}

const usage = `Usage of go2rtc:

  -c, --config   Path to config file or config string as YAML or JSON, support multiple
  -d, --daemon   Run in background
  -o, --output   Write a stream to stdout (name?format=nut&video&audio&speaker)
  -v, --version  Print version and exit
`

func Init() {
	var config flagConfig
	var daemon bool
	var version bool

	flag.Var(&config, "config", "")
	flag.Var(&config, "c", "")
	flag.BoolVar(&daemon, "daemon", false, "")
	flag.BoolVar(&daemon, "d", false, "")
	flag.StringVar(&Output, "output", "", "")
	flag.StringVar(&Output, "o", "", "")
	flag.BoolVar(&version, "version", false, "")
	flag.BoolVar(&version, "v", false, "")

	flag.Usage = func() { fmt.Fprint(os.Stderr, usage) }
	flag.Parse()

	revision, vcsTime := readRevisionTime()

	if version {
		fmt.Fprintf(os.Stderr, "go2rtc version %s (%s) %s/%s\n", Version, revision, runtime.GOOS, runtime.GOARCH)
		os.Exit(0)
	}

	if daemon && os.Getppid() != 1 {
		if runtime.GOOS == "windows" {
			fmt.Fprintln(os.Stderr, "Daemon mode is not supported on Windows")
			os.Exit(1)
		}
		if Output != "" {
			fmt.Fprintln(os.Stderr, "Output mode is not supported in daemon mode")
			os.Exit(1)
		}

		// Re-run the program in background and exit
		cmd := exec.Command(os.Args[0], os.Args[1:]...)
		if err := cmd.Start(); err != nil {
			fmt.Fprintln(os.Stderr, "Failed to start daemon:", err)
			os.Exit(1)
		}
		fmt.Fprintln(os.Stderr, "Running in daemon mode with PID:", cmd.Process.Pid)
		os.Exit(0)
	}

	UserAgent = "go2rtc/" + Version

	SetInfo("version", Version)
	SetInfo("revision", revision)

	if Output != "" {
		// Disable the default listeners, but keep the source modules available.
		// Explicit configuration can still enable a listener when needed.
		configs = append(configs, []byte(`{api: {listen: ""}, rtsp: {listen: ""}, webrtc: {listen: ""}}`))
	}

	initConfig(config)
	initLogger()

	platform := fmt.Sprintf("%s/%s", runtime.GOOS, runtime.GOARCH)
	Logger.Info().Str("version", Version).Str("platform", platform).Str("revision", revision).Msg("go2rtc")
	Logger.Debug().Str("version", runtime.Version()).Str("vcs.time", vcsTime).Msg("build")

	if ConfigPath != "" {
		Logger.Info().Str("path", ConfigPath).Msg("config")
	}

	var cfg struct {
		Mod struct {
			Modules []string `yaml:"modules"`
		} `yaml:"app"`
	}

	LoadConfig(&cfg)

	Modules = cfg.Mod.Modules
}

func readRevisionTime() (revision, vcsTime string) {
	if info, ok := debug.ReadBuildInfo(); ok {
		for _, setting := range info.Settings {
			switch setting.Key {
			case "vcs.revision":
				if len(setting.Value) > 7 {
					revision = setting.Value[:7]
				} else {
					revision = setting.Value
				}
			case "vcs.time":
				vcsTime = setting.Value
			case "vcs.modified":
				if setting.Value == "true" {
					revision += ".dirty"
				}
			}
		}

		// Check version from -buildvcs info
		// Format for tagged version : v1.9.13
		// Format for modified code:   v1.9.14-0.20251215184105-753d6617ab58+dirty
		if info.Main.Version != "v"+Version {
			// Format: 1.9.13+dev.753d661[.dirty]
			// Compatible with "awesomeversion" and "packaging.version" from python.
			// Version will be larger than the previous release, but smaller than the next release.
			Version += "+dev." + revision
		}
	}
	return
}
