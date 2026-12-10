// Package ownerverify lets Vera's public chat prove that a visitor is an account owner of the
// tenant's own product (Hadia first, plan A5/C3) and read what that owner may be told about their
// own account. The product keeps the accounts: this package only forwards the visitor's phone or
// email and code to the product's S2S owner-assist routes and carries its signed token between
// chat turns. Nothing is stored here.
//
// A tenant is switched on by a platform ProviderSetting row of type SettingsType named with the
// tenant slug, saved through POST /api/v1/admin/providers/configure:
//
//	base_url  the product API, e.g. https://api.hadiafrica.com (required)
//	api_key   the product's internal service key (optional; the fleet INTERNAL_SERVICE_KEY otherwise)
package ownerverify

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// SettingsType is the ProviderSetting type that switches owner verification on for a tenant.
const SettingsType = "customer_verify"

// ErrOff is returned when the tenant has no owner verification set up.
var ErrOff = errors.New("ownerverify: not set up for this tenant")

// ErrRefused is the product's refusal: a wrong or expired code, or a token that no longer holds.
var ErrRefused = errors.New("ownerverify: refused")

// SettingsSource reads one ProviderSetting row (type, name); a missing row is an empty map.
type SettingsSource func(ctx context.Context, providerType, providerName string) (map[string]string, error)

// Client forwards owner verification to the tenant's product.
type Client struct {
	Settings   SettingsSource
	DefaultKey string
	HTTP       *http.Client
}

// Challenge is the product's answer to Start.
type Challenge struct {
	ID        string `json:"challenge_id"`
	ExpiresIn int    `json:"expires_in"`
	Channel   string `json:"channel"`
}

// Verified is the product's answer to Check: the token for later turns and the owner's summary.
type Verified struct {
	Token     string  `json:"token"`
	ExpiresIn int     `json:"expires_in"`
	Summary   Summary `json:"summary"`
}

// Summary is what the product lets the assistant tell the owner. Text is ready for the prompt.
type Summary struct {
	FirstName string `json:"first_name"`
	Text      string `json:"text"`
}

type target struct {
	base string
	key  string
}

// Enabled reports whether the tenant has owner verification set up.
func (c *Client) Enabled(ctx context.Context, slug string) bool {
	_, err := c.target(ctx, slug)
	return err == nil
}

func (c *Client) target(ctx context.Context, slug string) (target, error) {
	if c == nil || c.Settings == nil || slug == "" {
		return target{}, ErrOff
	}
	s, err := c.Settings(ctx, SettingsType, slug)
	if err != nil {
		return target{}, ErrOff
	}
	base := strings.TrimSuffix(strings.TrimSpace(s["base_url"]), "/")
	u, perr := url.Parse(base)
	if base == "" || perr != nil || u.Scheme != "https" && u.Hostname() != "localhost" && !strings.HasSuffix(u.Hostname(), ".svc.cluster.local") {
		return target{}, ErrOff
	}
	key := strings.TrimSpace(s["api_key"])
	if key == "" {
		key = c.DefaultKey
	}
	if key == "" {
		return target{}, ErrOff
	}
	return target{base: base, key: key}, nil
}

// Start asks the product to send a code to the owner who registered with this phone or email.
// The answer looks the same whether or not such an owner exists.
func (c *Client) Start(ctx context.Context, slug, phone, email, clientIP string) (Challenge, error) {
	var out Challenge
	err := c.post(ctx, slug, "/start", map[string]string{"phone": phone, "email": email, "client_ip": clientIP}, &out)
	return out, err
}

// Check proves the code and returns the owner's token and summary.
func (c *Client) Check(ctx context.Context, slug, challengeID, code, phone, email string) (Verified, error) {
	var out Verified
	err := c.post(ctx, slug, "/check", map[string]string{"challenge_id": challengeID, "code": code, "phone": phone, "email": email}, &out)
	return out, err
}

// Context reads the owner's summary for a later chat turn.
func (c *Client) Context(ctx context.Context, slug, token string) (Summary, error) {
	var out Summary
	err := c.post(ctx, slug, "/context", map[string]string{"token": token}, &out)
	return out, err
}

func (c *Client) post(ctx context.Context, slug, path string, body any, out any) error {
	t, err := c.target(ctx, slug)
	if err != nil {
		return err
	}
	raw, err := json.Marshal(body)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, t.base+"/api/v1/s2s/owner-assist"+path, bytes.NewReader(raw))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-API-Key", t.key)
	hc := c.HTTP
	if hc == nil {
		hc = &http.Client{Timeout: 10 * time.Second}
	}
	resp, err := hc.Do(req)
	if err != nil {
		return fmt.Errorf("ownerverify: product unreachable: %w", err)
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	switch {
	case resp.StatusCode == http.StatusUnauthorized && path != "/context":
		// The product refused our key, not the visitor.
		return fmt.Errorf("ownerverify: product refused the service key")
	case resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusUnprocessableEntity:
		return ErrRefused
	case resp.StatusCode >= 300:
		return fmt.Errorf("ownerverify: product answered %d", resp.StatusCode)
	}
	if err := json.Unmarshal(data, out); err != nil {
		return fmt.Errorf("ownerverify: unreadable answer: %w", err)
	}
	return nil
}
