package roborock

import (
	"net/url"
	"testing"

	"github.com/AlexxIT/go2rtc/pkg/roborock"
)

// This test mutates package state and must not run in parallel.
func TestFreshSource(t *testing.T) {
	oldAuth, oldRefresh := Auth.UserData, Refresh
	t.Cleanup(func() {
		Auth.UserData, Refresh = oldAuth, oldRefresh
	})

	const source = "roborock://mqtt-eu.roborock.com:8883?u=user1&s=s1&k=k1&did=dev1&key=key1&pin=1234"

	// no auth - keep the link as is
	Auth.UserData, Refresh = nil, nil
	if got := freshSource(source); got != source {
		t.Fatalf("no auth: %s", got)
	}

	// same tokens - keep the link as is
	ui := &roborock.UserInfo{}
	ui.IoT.User, ui.IoT.Pass, ui.IoT.Domain = "user1", "s1", "k1"
	Auth.UserData = ui
	if got := freshSource(source); got != source {
		t.Fatalf("same tokens: %s", got)
	}

	// other account - keep the link as is
	ui.IoT.User = "user2"
	if got := freshSource(source); got != source {
		t.Fatalf("other account: %s", got)
	}

	// new tokens come from the refresh hook - replace only them
	ui.IoT.User = "user1"
	Refresh = func() {
		ui.IoT.Pass, ui.IoT.Domain = "s2", "k2"
	}

	u, err := url.Parse(freshSource(source))
	if err != nil {
		t.Fatal(err)
	}

	const want = "did=dev1&k=k2&key=key1&pin=1234&s=s2&u=user1"
	if u.Host != "mqtt-eu.roborock.com:8883" || u.RawQuery != want {
		t.Fatalf("new tokens: %s", u)
	}
}
