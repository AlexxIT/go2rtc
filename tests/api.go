package main

import (
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

func apiRequest(t *scenario, method, address, user, password string, want int) (http.Header, []byte) {
	req, err := http.NewRequest(method, address, nil)
	must(t, err)
	if user != "" {
		req.SetBasicAuth(user, password)
	}
	client := &http.Client{Transport: localHTTPClient.Transport, Timeout: 5 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := client.Do(req)
	must(t, err)
	defer res.Body.Close()
	b, err := io.ReadAll(io.LimitReader(res.Body, 16<<20))
	must(t, err)
	require(t, res.StatusCode == want, "%s %s: HTTP %d, want %d: %s", method, address, res.StatusCode, want, b)
	return res.Header, b
}
func httpReady(s *server, path string, want int) bool {
	status, _, _, err := request("GET", s.http+path, time.Second)
	return err == nil && status == want
}
func tcpReady(address string) bool {
	u, e := url.Parse(address)
	if e != nil {
		return false
	}
	c, e := net.DialTimeout("tcp", u.Host, time.Second)
	if e != nil {
		return false
	}
	c.Close()
	return true
}
func apiAuth(t *scenario, root, binary string) {
	s := newConfiguredServer(t, root, binary, serverOptions{configure: func(_ *server, c map[string]any) {
		c["api"].(map[string]string)["username"] = "ci-user"
		c["api"].(map[string]string)["password"] = "ci-pass"
		api := map[string]any{}
		for k, v := range c["api"].(map[string]string) {
			api[k] = v
		}
		api["local_auth"] = true
		c["api"] = api
	}, ready: func(s *server) bool {
		req, err := http.NewRequest("GET", s.api("streams"), nil)
		if err != nil {
			return false
		}
		req.SetBasicAuth("ci-user", "ci-pass")
		client := &http.Client{Transport: localHTTPClient.Transport, Timeout: time.Second}
		res, err := client.Do(req)
		if err != nil {
			return false
		}
		defer res.Body.Close()
		var v map[string]json.RawMessage
		return res.StatusCode == 200 && json.NewDecoder(res.Body).Decode(&v) == nil && v["base"] != nil
	}})
	h, _ := apiRequest(t, "GET", s.api("streams"), "", "", 401)
	require(t, strings.HasPrefix(h.Get("WWW-Authenticate"), "Basic "), "missing Basic auth challenge: %v", h)
	apiRequest(t, "GET", s.api("streams"), "ci-user", "wrong", 401)
	apiRequest(t, "GET", s.api("streams"), "wrong", "ci-pass", 401)
	apiRequest(t, "GET", s.api("streams"), "ci-user", "ci-pass", 200)
	// Verify unauthorized mutations do not take effect.
	apiRequest(t, "DELETE", s.api("streams", "src", "base"), "", "", 401)
	apiRequest(t, "GET", s.api("streams", "src", "base"), "ci-user", "ci-pass", 200)
	apiRequest(t, "POST", s.api("exit", "code", "0"), "", "", 401)
	s.proc.alive(t)
}
func apiLocalAuthBypass(t *scenario, root, binary string) {
	s := newConfiguredServer(t, root, binary, serverOptions{configure: func(_ *server, c map[string]any) {
		api := c["api"].(map[string]string)
		api["username"] = "ci-user"
		api["password"] = "ci-pass"
	}})
	apiRequest(t, "GET", s.api("streams"), "", "", 200)
}
func apiAllowPaths(t *scenario, root, binary string) {
	s := newConfiguredServer(t, root, binary, serverOptions{configure: func(_ *server, c map[string]any) {
		c["api"] = map[string]any{"listen": c["api"].(map[string]string)["listen"], "allow_paths": []string{"/api/streams", "/api/frame.jpeg"}}
	}, ready: func(s *server) bool {
		status, _, b, err := request("GET", s.api("frame.jpeg", "src", "__missing"), time.Second)
		return err == nil && status == 404 && strings.TrimSpace(string(b)) == "stream not found" && tcpReady(s.rtsp) && tcpReady(s.rtmp)
	}})
	apiRequest(t, "GET", s.api("streams"), "", "", 200)
	for _, path := range []string{"config", "log", "schemes", "stream.mp4"} {
		apiRequest(t, "GET", s.api(path, "src", "base"), "", "", 404)
	}
	apiRequest(t, "POST", s.api("exit", "code", "0"), "", "", 404)
	apiRequest(t, "POST", s.api("restart"), "", "", 404)
	s.snapshot(t)
}
func apiBasePath(t *scenario, root, binary string) {
	s := newConfiguredServer(t, root, binary, serverOptions{configure: func(s *server, c map[string]any) {
		api := c["api"].(map[string]string)
		api["base_path"] = "/rtc"
		api["origin"] = "*"
		api["static_dir"] = "static"
		must(t, os.Mkdir(filepath.Join(s.dir, "static"), 0755))
		must(t, os.WriteFile(filepath.Join(s.dir, "static", "ci.txt"), []byte("ci-static"), 0644))
		s.http += "/rtc"
	}})
	h, _ := apiRequest(t, "GET", s.api("streams"), "", "", 200)
	require(t, h.Get("Access-Control-Allow-Origin") == "*", "CORS header missing: %v", h)
	apiRequest(t, "GET", strings.TrimSuffix(s.http, "/rtc")+"/api/streams", "", "", 404)
	_, b := apiRequest(t, "GET", s.http+"/ci.txt", "", "", 200)
	require(t, string(b) == "ci-static", "static file: %q", b)
}
func apiUnsafeSources(t *scenario, root, binary string) {
	s := newServer(t, root, binary)
	for _, src := range []string{"exec:touch forbidden", "ffmpeg:fixture.mp4#raw=-f null"} {
		_, b := apiRequest(t, "PUT", s.api("streams", "name", "forbidden", "src", src), "", "", 400)
		require(t, strings.Contains(string(b), "insecure"), "unexpected rejection: %s", b)
		apiRequest(t, "PATCH", s.api("streams", "name", "forbidden", "src", src), "", "", 400)
		apiRequest(t, "POST", s.api("streams", "dst", "speaker", "src", src), "", "", 400)
	}
	apiRequest(t, "GET", s.api("streams", "src", "forbidden"), "", "", 404)
	require(t, len(s.children(t)) == 0, "unsafe source executed")
}
func apiDisabled(t *scenario, root, binary string) {
	s := newConfiguredServer(t, root, binary, serverOptions{configure: func(_ *server, c map[string]any) { c["api"].(map[string]string)["listen"] = "" }, ready: func(s *server) bool { return tcpReady(s.rtsp) && tcpReady(s.rtmp) }})
	require(t, !tcpReady(s.http), "disabled API listening")
	s.check(t, "rtsp-only", s.rtspInput("base"), mediaSpec{"h264", "aac", 160, 120, 48000}, 2.5)
}
func modules(t *scenario, root, binary string) {
	s := newConfiguredServer(t, root, binary, serverOptions{configure: func(_ *server, c map[string]any) {
		c["app"] = map[string]any{"modules": []string{"api", "rtsp", "exec", "ffmpeg"}}
		c["rtmp"].(map[string]string)["listen"] = ""
	}, ready: func(s *server) bool {
		status, _, b, err := request("GET", s.api("schemes"), time.Second)
		return err == nil && status == 200 && strings.Contains(string(b), `"ffmpeg"`) && tcpReady(s.rtsp)
	}})
	apiRequest(t, "GET", s.api("stream.mp4", "src", "base"), "", "", 404)
	require(t, !tcpReady(s.rtmp), "disabled RTMP listening")
	_, b := apiRequest(t, "GET", s.api("schemes"), "", "", 200)
	var schemes []string
	must(t, json.Unmarshal(b, &schemes))
	require(t, !strings.Contains(string(b), `"rtmp"`), "disabled RTMP registered: %s", b)
	s.check(t, "enabled-rtsp", s.rtspInput("base"), mediaSpec{"h264", "aac", 160, 120, 48000}, 2.5)
}
func configOverride(t *scenario, root, binary string) {
	s := newConfiguredServer(t, root, binary, serverOptions{args: []string{"-c", `{rtsp: {default_query: "video=h264"}}`, "-c", `{"rtsp":{"default_query":"audio=aac"}}`}, configure: func(_ *server, c map[string]any) { c["rtsp"].(map[string]string)["default_query"] = "video&audio" }})
	exactTracks(t, s, "last-config-wins", "base", map[string]int{"aac": 1})
}

func nonLoopbackIP(t *scenario) string {
	addrs, err := net.InterfaceAddrs()
	must(t, err)
	for _, a := range addrs {
		ip, _, err := net.ParseCIDR(a.String())
		if err == nil && ip.To4() != nil && !ip.IsLoopback() && ip.IsGlobalUnicast() {
			return ip.String()
		}
	}
	t.failf("no non-loopback IPv4 interface; run with a normal network namespace")
	return ""
}

func apiRemoteAuth(t *scenario, root, binary string) {
	ip := nonLoopbackIP(t)
	s := newConfiguredServer(t, root, binary, serverOptions{configure: func(s *server, c map[string]any) {
		api := c["api"].(map[string]string)
		_, port, err := net.SplitHostPort(api["listen"])
		must(t, err)
		api["listen"] = net.JoinHostPort(ip, port)
		api["username"] = "ci-user"
		api["password"] = "ci-pass"
		s.http = "http://" + api["listen"]
	}, ready: func(s *server) bool { return httpReady(s, "/api/streams", 401) }})
	apiRequest(t, "GET", s.api("streams"), "", "", 401)
	apiRequest(t, "GET", s.api("streams"), "ci-user", "wrong", 401)
	apiRequest(t, "GET", s.api("streams"), "ci-user", "ci-pass", 200)
}

func rtspDisabled(t *scenario, root, binary string) {
	s := newConfiguredServer(t, root, binary, serverOptions{configure: func(_ *server, c map[string]any) { c["rtsp"].(map[string]string)["listen"] = "" }, ready: func(s *server) bool {
		status, _, b, e := request("GET", s.api("stream.ts", "src", "__missing"), time.Second)
		return e == nil && status == 404 && strings.TrimSpace(string(b)) == "stream not found"
	}})
	require(t, !tcpReady(s.rtsp), "disabled RTSP listening")
	// exec over stdout is independent of the RTSP server.
	s.check(t, "pipe-without-rtsp", s.httpInput("stream.ts", "exec_ts"), mediaSpec{"h264", "aac", 160, 120, 48000}, 2.5)
	status, _, b, e := request("GET", s.api("streams", "src", "exec_rtsp", "video", "h264"), 5*time.Second)
	must(t, e)
	require(t, status == 500 && strings.Contains(string(b), "rtsp module disabled"), "RTSP exec: %d %s", status, b)
}
