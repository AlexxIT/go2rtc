package ufanet

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	cameraPageSize  = 50
	cameraPageLimit = 100
	catalogTTL      = time.Minute
)

// Camera is an entry in the account's live stream catalog.
type Camera struct {
	Ref     string
	Name    string
	Kind    string
	Streams int

	number cameraNumber
}

type cameraNumber string

func (n *cameraNumber) UnmarshalJSON(b []byte) error {
	var s string
	if err := json.Unmarshal(b, &s); err == nil {
		*n = cameraNumber(strings.TrimSpace(s))
		return nil
	}
	if _, err := strconv.ParseUint(string(b), 10, 64); err != nil {
		return errors.New("invalid UCAMS camera number")
	}
	*n = cameraNumber(b)
	return nil
}

type intercom struct {
	Number cameraNumber `json:"cctv_number"`
	Name   string       `json:"custom_name"`
	View   string       `json:"string_view"`
}

type cameraPage struct {
	Results []struct {
		Number  cameraNumber `json:"number"`
		Title   string       `json:"title"`
		Address string       `json:"address"`
		Streams int          `json:"streams_count"`
	} `json:"results"`
	Page *struct {
		Next *int `json:"next"`
	} `json:"page"`
}

func makeCamera(number cameraNumber, kind string, names ...string) Camera {
	sum := sha256.Sum256([]byte(number))
	c := Camera{Ref: hex.EncodeToString(sum[:12]), Name: "Ufanet " + kind, Kind: kind, number: number}
	for _, name := range names {
		if name = strings.TrimSpace(name); name != "" {
			c.Name = name
			break
		}
	}
	return c
}

// Cameras returns cameras assigned to this account, including shared intercoms.
func (c *Client) Cameras(ctx context.Context, refresh bool) ([]Camera, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := c.loadCameras(ctx, refresh); err != nil {
		return nil, err
	}
	return slices.Clone(c.cameras), nil
}

func (c *Client) loadCameras(ctx context.Context, refresh bool) error {
	if !refresh && time.Since(c.readAt) < catalogTTL {
		return nil
	}

	found := map[cameraNumber]Camera{}
	for _, path := range []string{"/api/v0/skud/shared/", "/api/v0/skud/"} {
		var list []intercom
		if err := c.accountRequest(ctx, path, &list); err != nil {
			return err
		}
		for _, cam := range list {
			if cam.Number != "" {
				found[cam.Number] = makeCamera(cam.Number, "intercom", cam.Name, cam.View)
			}
		}
	}
	if err := c.loadStandaloneCameras(ctx, found); err != nil {
		return err
	}
	c.loadMissingStreamCounts(ctx, found)

	c.cameras = make([]Camera, 0, len(found))
	for _, cam := range found {
		// The Android player offers a second stream for a count above one
		// and a third stream when the provider advertises exactly three.
		switch {
		case cam.Streams == 3:
		case cam.Streams > 1:
			cam.Streams = 2
		default:
			cam.Streams = 1
		}
		c.cameras = append(c.cameras, cam)
	}
	slices.SortFunc(c.cameras, func(a, b Camera) int {
		if n := strings.Compare(a.Name, b.Name); n != 0 {
			return n
		}
		return strings.Compare(a.Ref, b.Ref)
	})
	c.readAt = time.Now()
	return nil
}

func (c *Client) loadStandaloneCameras(ctx context.Context, found map[cameraNumber]Camera) error {
	seen := map[int]bool{}
	for page := 1; ; {
		if page < 1 || seen[page] || len(seen) == cameraPageLimit {
			return errors.New("invalid UCAMS camera pagination")
		}
		seen[page] = true
		in := map[string]any{
			"page": page, "page_size": cameraPageSize, "order_by": "addr_asc",
			"fields": []string{"number", "title", "address", "streams_count"},
		}
		var out cameraPage
		if err := c.cameraRequest(ctx, "/api/v0/cameras/my/", in, &out); err != nil {
			return err
		}
		if out.Page == nil || out.Results == nil {
			return errors.New("invalid UCAMS camera catalog")
		}
		for _, cam := range out.Results {
			if cam.Number == "" {
				continue
			}
			item, exists := found[cam.Number]
			if !exists {
				item = makeCamera(cam.Number, "camera", cam.Title, cam.Address)
			}
			if cam.Streams > 0 {
				item.Streams = cam.Streams
			}
			found[cam.Number] = item
		}
		if out.Page.Next == nil {
			return nil
		}
		page = *out.Page.Next
	}
}

func (c *Client) loadMissingStreamCounts(ctx context.Context, found map[cameraNumber]Camera) {
	var numbers []cameraNumber
	for number, camera := range found {
		if camera.Streams <= 0 {
			numbers = append(numbers, number)
		}
	}
	slices.Sort(numbers)
	for batch := range slices.Chunk(numbers, cameraPageSize) {
		payload := map[string]any{
			"fields": []string{"number", "streams_count"}, "numbers": batch,
		}
		var details struct {
			Results []struct {
				Number  cameraNumber `json:"number"`
				Streams int          `json:"streams_count"`
			} `json:"results"`
		}
		if err := c.cameraRequest(ctx, "/api/v0/cameras/this/", payload, &details); err != nil {
			// The primary stream remains available when metadata is missing.
			return
		}
		for _, row := range details.Results {
			if camera, ok := found[row.Number]; ok && row.Streams > 0 {
				camera.Streams = row.Streams
				found[row.Number] = camera
			}
		}
	}
}

// LiveURL obtains a new HTTPS source URL for a stream in the account catalog.
func (c *Client) LiveURL(ctx context.Context, ref string, stream int) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := c.loadCameras(ctx, false); err != nil {
		return "", err
	}
	for _, cam := range c.cameras {
		if cam.Ref == ref {
			if stream < 1 || stream > cam.Streams {
				return "", errors.New("Ufanet camera does not expose the selected stream")
			}
			return c.liveURL(ctx, cam.number, stream)
		}
	}
	return "", errors.New("Ufanet camera is not available in this account")
}

func (c *Client) liveURL(ctx context.Context, number cameraNumber, stream int) (string, error) {
	in := map[string]any{
		"fields":  []string{"number", "token_l", "server"},
		"numbers": []cameraNumber{number}, "token_l_ttl": tokenTTL,
	}
	var out struct {
		Results []struct {
			Number cameraNumber            `json:"number"`
			Token  string                  `json:"token_l"`
			Server struct{ Domain string } `json:"server"`
		} `json:"results"`
	}
	if err := c.cameraRequest(ctx, "/api/v0/cameras/this/", in, &out); err != nil {
		return "", err
	}
	if len(out.Results) != 1 || out.Results[0].Number != number || out.Results[0].Token == "" {
		return "", errors.New("UCAMS did not return a live token for the selected camera")
	}
	cam := out.Results[0]
	media, err := url.Parse("https://" + cam.Server.Domain)
	if err != nil || media.Hostname() == "" || media.User != nil ||
		media.Host != cam.Server.Domain || media.Path != "" || media.RawQuery != "" || media.Fragment != "" {
		return "", errors.New("UCAMS returned an invalid media host")
	}
	media.Path = "/" + string(number) + "/index.m3u8"
	media.RawPath = "/" + url.PathEscape(string(number)) + "/index.m3u8"
	media.RawQuery = url.Values{"token": {cam.Token}, "tracks": {"v" + strconv.Itoa(stream) + "a1"}}.Encode()
	return media.String(), nil
}
