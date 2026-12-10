package ownerverify

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
)

func settingsFor(rows map[string]map[string]string) SettingsSource {
	return func(_ context.Context, typ, name string) (map[string]string, error) {
		if typ != SettingsType {
			return nil, nil
		}
		return rows[name], nil
	}
}

func TestClientForwardsWithTheTenantKey(t *testing.T) {
	var gotKey, gotPath string
	var gotBody map[string]string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotKey, gotPath = r.Header.Get("X-API-Key"), r.URL.Path
		_ = json.NewDecoder(r.Body).Decode(&gotBody)
		_, _ = w.Write([]byte(`{"challenge_id":"c1","expires_in":300,"channel":"whatsapp"}`))
	}))
	defer srv.Close()
	// Product URLs must be https; localhost is the one plain exception, for tests and dev.
	base := "http://localhost" + srv.URL[len("http://127.0.0.1"):]
	c := &Client{Settings: settingsFor(map[string]map[string]string{
		"hadia": {"base_url": base, "api_key": "tenant-key"},
	}), DefaultKey: "fleet-key", HTTP: srv.Client()}

	ch, err := c.Start(context.Background(), "hadia", "0712345678", "", "203.0.113.9")
	if err != nil {
		t.Fatal(err)
	}
	if ch.ID != "c1" || gotKey != "tenant-key" || gotPath != "/api/v1/s2s/owner-assist/start" {
		t.Fatalf("challenge %+v, key %q, path %q", ch, gotKey, gotPath)
	}
	if gotBody["phone"] != "0712345678" || gotBody["client_ip"] != "203.0.113.9" {
		t.Fatalf("body %v", gotBody)
	}
}

func TestClientFallsBackToTheFleetKey(t *testing.T) {
	var gotKey string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotKey = r.Header.Get("X-API-Key")
		_, _ = w.Write([]byte(`{"first_name":"Amina","text":"Registry: Wedding"}`))
	}))
	defer srv.Close()
	base := "http://localhost" + srv.URL[len("http://127.0.0.1"):]
	c := &Client{Settings: settingsFor(map[string]map[string]string{"hadia": {"base_url": base}}), DefaultKey: "fleet-key"}
	s, err := c.Context(context.Background(), "hadia", "tok")
	if err != nil || s.FirstName != "Amina" || gotKey != "fleet-key" {
		t.Fatalf("summary %+v, err %v, key %q", s, err, gotKey)
	}
}

func TestClientRefusalsAndOff(t *testing.T) {
	status := http.StatusUnprocessableEntity
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(status)
		_, _ = w.Write([]byte(`{"code":"otp_invalid"}`))
	}))
	defer srv.Close()
	base := "http://localhost" + srv.URL[len("http://127.0.0.1"):]
	c := &Client{Settings: settingsFor(map[string]map[string]string{
		"hadia": {"base_url": base},
		"plain": {"base_url": "http://example.com"},
	}), DefaultKey: "fleet-key"}

	if _, err := c.Check(context.Background(), "hadia", "c1", "123456", "0712345678", ""); !errors.Is(err, ErrRefused) {
		t.Fatalf("wrong code: %v, want ErrRefused", err)
	}
	status = http.StatusUnauthorized
	if _, err := c.Context(context.Background(), "hadia", "old"); !errors.Is(err, ErrRefused) {
		t.Fatalf("stale token: %v, want ErrRefused", err)
	}
	if _, err := c.Start(context.Background(), "hadia", "0712345678", "", ""); err == nil || errors.Is(err, ErrRefused) {
		t.Fatalf("refused key on start: %v, want a service error", err)
	}
	if c.Enabled(context.Background(), "other") || c.Enabled(context.Background(), "plain") {
		t.Fatal("a tenant without a row, or with a plain http product URL, must be off")
	}
	if _, err := c.Start(context.Background(), "other", "0712345678", "", ""); !errors.Is(err, ErrOff) {
		t.Fatalf("no row: %v, want ErrOff", err)
	}
}
