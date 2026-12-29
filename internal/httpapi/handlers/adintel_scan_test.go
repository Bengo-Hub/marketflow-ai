package handlers

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/alicebob/miniredis/v2"
	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
	"go.uber.org/zap"

	"github.com/bengobox/marketflow-ai/internal/adintel"
)

// Each competitor costs one search, in the business's own country, or where the job asks for it. An
// empty answer at home is not searched again in the same scan: the job asks anywhere next time.
func TestScanOneSearchPerCompetitor(t *testing.T) {
	var mu sync.Mutex
	var asked []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		asked = append(asked, r.URL.Query().Get("text")+"@"+r.URL.Query().Get("region"))
		mu.Unlock()
		if r.URL.Query().Get("text") == "abroad.com" {
			_, _ = w.Write([]byte(`{"ad_creatives":[{"advertiser_id":"AR1","advertiser":"Rival","ad_creative_id":"CR1","format":"video","total_days_shown":30}]}`))
			return
		}
		_, _ = w.Write([]byte(`{"error":"Google hasn't returned any results for this query."}`))
	}))
	t.Cleanup(srv.Close)
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	s := adintel.NewSearcher(func(context.Context) adintel.Settings { return adintel.Settings{Key: "k"} }, rdb, "test")
	s.Base = srv.URL
	h := NewAdIntelHandler(s, zap.NewNop())
	b, _ := json.Marshal(map[string]any{"tenant_id": uuid.NewString(), "country": "UG", "competitors": 3,
		"queries": []string{"home.co.ug", "abroad.com"}, "regions": map[string]string{"abroad.com": adintel.RegionAnywhere}})
	w := httptest.NewRecorder()
	h.Scan(w, httptest.NewRequest(http.MethodPost, "/", strings.NewReader(string(b))))
	if w.Code != http.StatusOK {
		t.Fatalf("status %d: %s", w.Code, w.Body.String())
	}
	if got := strings.Join(asked, " "); got != "home.co.ug@2800 abroad.com@" {
		t.Fatalf("one search each, at home or anywhere: %q", got)
	}
	var out struct {
		Results []struct {
			Query, Region string
			Ads           []map[string]any
		}
	}
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil || len(out.Results) != 2 {
		t.Fatalf("both answered: %v %s", err, w.Body.String())
	}
	if out.Results[0].Region != "2800" || len(out.Results[0].Ads) != 0 || out.Results[1].Region != "anywhere" || len(out.Results[1].Ads) != 1 {
		t.Fatalf("each result says where it was searched: %s", w.Body.String())
	}
}
