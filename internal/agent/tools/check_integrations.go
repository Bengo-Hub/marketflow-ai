package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"time"

	"github.com/google/uuid"
	"go.uber.org/zap"
)

// CheckIntegrations tells which pages, ad accounts and calendar the business itself has connected
// (marketflow-api marketingos.Results.Connected). The agent calls this BEFORE attempting to set up
// a campaign so it can tell the user what's missing. It once read the platform's own app settings,
// which said "connected" to every business.
type CheckIntegrations struct {
	apiBaseURL string
	apiKey     string
	http       *http.Client
	logger     *zap.Logger
}

func NewCheckIntegrations(apiBaseURL, apiKey string, logger *zap.Logger) *CheckIntegrations {
	return &CheckIntegrations{
		apiBaseURL: apiBaseURL,
		apiKey:     apiKey,
		http:       serviceHTTP(10 * time.Second),
		logger:     logger.Named("tool.check_integrations"),
	}
}

// connections are the kinds of account a business can connect, by the key the agent reads.
var connections = []struct{ key, kind, label string }{
	{"meta_ads", "meta_ad_account", "Meta ad account"},
	{"facebook", "facebook_page", "Facebook Page"},
	{"instagram", "instagram_business", "Instagram account"},
	{"google_ads", "google_ads_customer", "Google Ads"},
	{"google_business", "google_business_location", "Google Business Profile"},
	{"youtube", "youtube_channel", "YouTube channel"},
	{"tiktok_ads", "tiktok_advertiser", "TikTok ad account"},
	{"tiktok", "tiktok_creator", "TikTok account"},
	{"google_calendar", "google_calendar", "Google Calendar"},
}

// connectPath is the portal page where an account is connected.
const connectPath = "/settings/integrations"

func (*CheckIntegrations) Name() string { return "check_integrations" }
func (*CheckIntegrations) Description() string {
	return "Checks which accounts this business has connected: Meta ad account, Facebook Page, Instagram, Google Ads, Google Business Profile, YouTube, TikTok and Google Calendar. Call this before suggesting campaign creation to verify the required account is connected. Returns {account: {connected, label, setup_path}}."
}
func (*CheckIntegrations) Schema() map[string]any {
	return map[string]any{"type": "object", "properties": map[string]any{}}
}

// connectedKinds are the kinds of account the business itself has connected and working. An answer
// that cannot be read is an error, never "not connected": that would send the owner to connect an
// account again.
func connectedKinds(ctx context.Context, c *http.Client, baseURL, apiKey string, tenantID uuid.UUID) (map[string]bool, error) {
	body, status, err := readFigures(ctx, c, baseURL, apiKey, resultsPath, tenantID, 1)
	if err != nil {
		return nil, err
	}
	var res struct {
		Connected []string `json:"connected_accounts"`
	}
	if status >= 300 || json.Unmarshal(body, &res) != nil {
		return nil, fmt.Errorf("the connected accounts could not be read (status %d)", status)
	}
	have := map[string]bool{}
	for _, k := range res.Connected {
		have[k] = true
	}
	return have, nil
}

func (t *CheckIntegrations) Invoke(ctx context.Context, tenantID uuid.UUID, _ string) (string, error) {
	have, err := connectedKinds(ctx, t.http, t.apiBaseURL, t.apiKey, tenantID)
	if err != nil {
		return "", fmt.Errorf("check_integrations: %w", err)
	}
	out := map[string]any{}
	for _, c := range connections {
		out[c.key] = map[string]any{"connected": have[c.kind], "label": c.label, "setup_path": connectPath}
	}
	b, _ := json.Marshal(out)
	return string(b), nil
}
