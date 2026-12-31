package ufanet

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"
)

const (
	accountURL = "https://dom.ufanet.ru"
	cameraURL  = "https://cloud.ucams.ru"
	tokenTTL   = 20800
)

var errUnauthorized = errors.New("Ufanet authorization rejected")

var providerHTTP = &http.Client{
	Timeout: 10 * time.Second,
	CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	},
}

// Client holds one account's credentials, tokens and camera inventory.
type Client struct {
	http       *http.Client
	accountURL string
	cameraURL  string
	contract   string
	password   string

	mu      sync.Mutex
	access  accessToken
	refresh string
	ucams   accessToken
	cameras []Camera
	readAt  time.Time
}

func New(contract, password string) *Client {
	return &Client{
		http:       providerHTTP,
		accountURL: accountURL,
		cameraURL:  cameraURL,
		contract:   contract,
		password:   password,
	}
}

func (c *Client) request(ctx context.Context, method, base, path, auth string, in, out any) error {
	var body io.Reader
	if in != nil {
		data, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, base+path, body)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	if in != nil || method == http.MethodPost {
		req.Header.Set("Content-Type", "application/json")
	}
	if auth != "" {
		req.Header.Set("Authorization", auth)
	}
	res, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	switch res.StatusCode {
	case http.StatusUnauthorized, http.StatusForbidden:
		return errUnauthorized
	}
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return fmt.Errorf("Ufanet %s %s returned HTTP %d", method, path, res.StatusCode)
	}
	if err = json.NewDecoder(io.LimitReader(res.Body, 4<<20)).Decode(out); err != nil {
		return fmt.Errorf("invalid Ufanet JSON from %s", path)
	}
	return nil
}

type accessToken struct {
	value   string
	expires int64
}

func parseAccessToken(value string) accessToken {
	token := accessToken{value: value}
	_, tail, ok := strings.Cut(value, ".")
	if !ok {
		return token
	}
	claims, signature, ok := strings.Cut(tail, ".")
	if !ok || strings.Contains(signature, ".") {
		return token
	}
	data, err := base64.RawURLEncoding.DecodeString(claims)
	if err != nil {
		return token
	}
	var body struct{ Exp int64 }
	if json.Unmarshal(data, &body) == nil {
		token.expires = body.Exp
	}
	return token
}

func (t accessToken) valid() bool {
	return t.expires > time.Now().Add(time.Minute).Unix()
}

type tokenPair struct {
	Access  string `json:"access"`
	Refresh string `json:"refresh"`
}

func (c *Client) accountToken(ctx context.Context) (string, error) {
	if c.access.valid() {
		return c.access.value, nil
	}
	if c.refresh != "" {
		var pair tokenPair
		in := map[string]string{"token": c.refresh}
		err := c.request(ctx, http.MethodPost, c.accountURL, "/api/v1/auth/refresh/", "", in, &pair)
		if err == nil && pair.Access != "" && pair.Refresh != "" {
			c.saveTokens(pair)
			return c.access.value, nil
		}
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
	}
	var login struct {
		Token tokenPair `json:"token"`
	}
	in := map[string]string{"contract": c.contract, "password": c.password}
	if err := c.request(ctx, http.MethodPost, c.accountURL, "/api/v1/auth/auth_by_contract/", "", in, &login); err != nil {
		return "", err
	}
	if login.Token.Access == "" || login.Token.Refresh == "" {
		return "", errors.New("Ufanet login did not return an access and refresh token")
	}
	c.saveTokens(login.Token)
	return c.access.value, nil
}

func (c *Client) saveTokens(pair tokenPair) {
	c.access = parseAccessToken(strings.TrimPrefix(pair.Access, "JWT "))
	c.refresh = strings.TrimPrefix(pair.Refresh, "JWT ")
	c.ucams = accessToken{}
}

func (c *Client) accountRequest(ctx context.Context, path string, out any) error {
	for range 2 {
		token, err := c.accountToken(ctx)
		if err != nil {
			return err
		}
		err = c.request(ctx, http.MethodGet, c.accountURL, path, "JWT "+token, nil, out)
		if !errors.Is(err, errUnauthorized) {
			return err
		}
		c.access = accessToken{}
	}
	return errUnauthorized
}

func (c *Client) cameraToken(ctx context.Context) (string, error) {
	if c.ucams.valid() {
		return c.ucams.value, nil
	}
	for range 2 {
		token, err := c.accountToken(ctx)
		if err != nil {
			return "", err
		}
		var out struct{ Token string }
		path := fmt.Sprintf("/api/v0/auth/?ttl=%d", tokenTTL)
		err = c.request(ctx, http.MethodPost, c.cameraURL, path, "JWT "+token, nil, &out)
		if errors.Is(err, errUnauthorized) {
			c.access = accessToken{}
			continue
		}
		if err != nil {
			return "", err
		}
		out.Token = strings.TrimPrefix(out.Token, "Bearer ")
		if out.Token == "" {
			return "", errors.New("UCAMS did not return an access token")
		}
		c.ucams = parseAccessToken(out.Token)
		return out.Token, nil
	}
	return "", errUnauthorized
}

func (c *Client) cameraRequest(ctx context.Context, path string, in, out any) error {
	for range 2 {
		token, err := c.cameraToken(ctx)
		if err != nil {
			return err
		}
		err = c.request(ctx, http.MethodPost, c.cameraURL, path, "Bearer "+token, in, out)
		if !errors.Is(err, errUnauthorized) {
			return err
		}
		c.ucams = accessToken{}
	}
	return errUnauthorized
}
