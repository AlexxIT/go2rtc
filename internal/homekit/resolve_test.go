package homekit

import (
	"testing"

	"github.com/AlexxIT/go2rtc/pkg/hksv"
	"github.com/AlexxIT/go2rtc/pkg/mdns"
	"github.com/stretchr/testify/require"
)

// With several accessories, each is found by the Host header its controller
// sends: the instance name with its DNS escapes rewritten to percent escapes
// by the API listener.
func TestResolveInstanceHost(t *testing.T) {
	prev := hosts
	t.Cleanup(func() { hosts = prev })
	hosts = map[string]*hksv.Server{}

	want := map[string]string{
		"Hallway 0CCD": "Hallway%200CCD._hap._tcp.local",
		"Kid's Room":   "Kid%27s%20Room._hap._tcp.local",
		"Kids Room":    "Kids%20Room._hap._tcp.local",
		"Living.Room":  "Living%2ERoom._hap._tcp.local",
		"Bad_Name":     "Bad_Name._hap._tcp.local",
		"Café":         "Caf%C3%A9._hap._tcp.local",
		"50% Fan":      "50%25%20Fan._hap._tcp.local",
	}
	servers := map[string]*hksv.Server{}
	for name := range want {
		servers[name] = &hksv.Server{}
		addHost(&mdns.ServiceEntry{Name: name}, servers[name])
	}
	for name, host := range want {
		require.Same(t, servers[name], resolve(host), host)
	}
	// The name the host is advertised under keeps working.
	require.Same(t, servers["Hallway 0CCD"], resolve("Hallway-0CCD._hap._tcp.local"))
}
