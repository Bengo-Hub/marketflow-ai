package handlers

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/bengobox/marketflow-ai/internal/adintel"
	"github.com/bengobox/marketflow-ai/internal/registry"
	"github.com/google/uuid"
	"go.uber.org/zap"
)

// AdIntelHandler serves the competitor scan (Sprint 24) and the complaint report (Fix step).
type AdIntelHandler struct {
	searcher   *adintel.Searcher
	complaints *adintel.Complaints
	credits    CreditSpender
	decider    adintel.Decider
	models     adintel.Completer
	logger     *zap.Logger
	// resolver turns a competitor's plain name into its website for the search (owner
	// 2026-11-29); nil searches names as they are.
	resolver *adintel.Resolver
	// prices is the registry a complaint report is priced from (WithPrices).
	prices PriceSource
}

// WithResolver looks up a plain competitor name's website before searching its ads.
func (h *AdIntelHandler) WithResolver(r *adintel.Resolver) *AdIntelHandler {
	h.resolver = r
	return h
}

// WithTagging lets the scan tag its top winners (the decide layer) and summarise them for the Ads
// Specialist (the model router). Without it the scan returns untagged winners, as before.
func (h *AdIntelHandler) WithTagging(d adintel.Decider, m adintel.Completer) *AdIntelHandler {
	h.decider = d
	h.models = m
	return h
}

// WithCredits charges for fresh complaint reports; nil leaves them free (local development).
func (h *AdIntelHandler) WithCredits(c CreditSpender) *AdIntelHandler {
	h.credits = c
	return h
}

func NewAdIntelHandler(s *adintel.Searcher, logger *zap.Logger) *AdIntelHandler {
	return &AdIntelHandler{searcher: s, logger: logger.Named("adintel")}
}

// WithComplaints wires the Serper complaint report.
func (h *AdIntelHandler) WithComplaints(c *adintel.Complaints) *AdIntelHandler {
	h.complaints = c
	return h
}

// Complaints handles POST /api/v1/internal/adintel/complaints {tenant_id, query, country} (S2S,
// marketflow-api for the owner's request): complaint themes in the niche, for the owner to confirm
// before any theme shapes an ad.
func (h *AdIntelHandler) Complaints(w http.ResponseWriter, r *http.Request) {
	if h.complaints == nil {
		writeError(w, http.StatusServiceUnavailable, "complaint search is not configured")
		return
	}
	var req struct {
		TenantID string `json:"tenant_id"`
		Query    string `json:"query"`
		Country  string `json:"country"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&req); err != nil || req.TenantID == "" {
		writeError(w, http.StatusBadRequest, "tenant_id and query are required")
		return
	}
	tid, err := uuid.Parse(req.TenantID)
	if err != nil {
		writeError(w, http.StatusBadRequest, "tenant_id must be a UUID")
		return
	}
	// A fresh report costs real searches, so it costs one credit; a cached one is free. The key
	// is per tenant, query and month, so a retry within the month is never charged twice: a retry
	// after a refunded failure, after a timeout or while the first is still running reuses the key,
	// and subscriptions-api answers a key it has seen as already paid. The key normalises the query
	// and the country exactly as the report cache does, so "KE", "ke" and no country are one report.
	key := ""
	if h.credits != nil && !h.complaints.Cached(r.Context(), req.Query, req.Country) {
		key = fmt.Sprintf("complaints:%s:%s:%s", tid, time.Now().UTC().Format("2006-01"), complaintKey(req.Query, req.Country))
		units := int64(fixedPrice(r.Context(), h.prices, registry.ComplaintReport, 1))
		var dec CreditDecision
		var err error
		if s, ok := h.credits.(interface {
			SpendFor(context.Context, uuid.UUID, int64, string, string) (CreditDecision, error)
		}); ok {
			dec, err = s.SpendFor(r.Context(), tid, units, key, "Complaint report")
		} else {
			dec, err = h.credits.Spend(r.Context(), tid, units, key)
		}
		if err != nil {
			// The answer is unknown: the spend may have gone through, so it is refunded (a no-op when
			// it did not), and the retry the message asks for is then free under the same key.
			h.logger.Warn("complaint report credit check failed", zap.String("tenant", req.TenantID), zap.Error(err))
			rctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 5*time.Second)
			if rerr := h.credits.Refund(rctx, tid, key); rerr != nil {
				h.logger.Warn("complaint report refund failed", zap.String("tenant", req.TenantID), zap.Error(rerr))
			}
			cancel()
			writeError(w, http.StatusServiceUnavailable, "AI credits could not be checked right now, try again shortly")
			return
		}
		if !dec.Allowed {
			writeCreditsExhausted(w, "")
			return
		}
	}
	report, err := h.complaints.Report(r.Context(), req.TenantID, req.Query, req.Country)
	if key != "" && (err != nil || len(report.Themes) == 0) {
		// Nothing was produced, so nothing is owed.
		rctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 5*time.Second)
		if rerr := h.credits.Refund(rctx, tid, key); rerr != nil {
			h.logger.Warn("complaint report refund failed", zap.String("tenant", req.TenantID), zap.Error(rerr))
		}
		cancel()
	}
	switch {
	case err == nil:
		writeJSON(w, http.StatusOK, report)
	case errors.Is(err, adintel.ErrQuota), errors.Is(err, adintel.ErrTenantShare):
		writeError(w, http.StatusTooManyRequests, err.Error())
	default:
		h.logger.Warn("complaint report failed", zap.String("tenant", req.TenantID), zap.Error(err))
		writeError(w, http.StatusBadGateway, "the complaint search failed; try again later")
	}
}

func complaintKey(query, country string) string {
	if country == "" {
		country = "ke" // the report's default country (adintel normalCountry)
	}
	sum := sha256.Sum256([]byte(strings.ToLower(strings.TrimSpace(query)) + "|" + strings.ToLower(country)))
	return hex.EncodeToString(sum[:8])
}

// maxScanQueries bounds one scan; a tenant's monthly share is far smaller anyway.
const maxScanQueries = 10

// Scan handles POST /api/v1/internal/adintel/scan {tenant_id, queries, country, regions, brand,
// competitors} (S2S, the research job): each competitor's winners, top 10. The job sends the
// competitors that are due, the longest unread first. Each costs one search, in the business's own
// country unless regions names another place for it ("anywhere" after an empty answer at home).
// Cached answers are free. A used platform pool stops the scan with quota_used, which stops the job
// for every tenant. A used tenant share affects only this tenant, with share_used: cached queries
// are still answered, and the others are left out of results, so the job keeps their earlier
// winners.
//
// The top winners across the scan then get decide tags (hook, angle, offer and relevance to brand,
// the tenant's own brand context) within the separate details budget, and summary is a short brief
// for the Ads Specialist built from those tags and shapes only. Neither can fail the scan.
func (h *AdIntelHandler) Scan(w http.ResponseWriter, r *http.Request) {
	var req struct {
		TenantID string   `json:"tenant_id"`
		Queries  []string `json:"queries"`
		// Country is the business's two-letter country; Regions is where to search for a
		// competitor instead, by its name as sent in queries.
		Country string            `json:"country"`
		Regions map[string]string `json:"regions"`
		// Competitors is how many the business follows in all, which sizes its monthly share.
		Competitors int    `json:"competitors"`
		Brand       string `json:"brand"`
		// Domains are websites the owner confirmed or corrected, by competitor name.
		Domains map[string]string `json:"domains"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&req); err != nil || req.TenantID == "" || len(req.Queries) == 0 {
		writeError(w, http.StatusBadRequest, "tenant_id and queries are required")
		return
	}
	if len(req.Queries) > maxScanQueries {
		req.Queries = req.Queries[:maxScanQueries]
	}
	type result struct {
		Query string       `json:"query"`
		Ads   []adintel.Ad `json:"ads,omitempty"`
		Error string       `json:"error,omitempty"`
		// Domain is the website searched for a plain name, Region where it was searched.
		Domain string `json:"domain,omitempty"`
		Region string `json:"region,omitempty"`
	}
	out := struct {
		Results   []result `json:"results"`
		QuotaUsed bool     `json:"quota_used"`
		ShareUsed bool     `json:"share_used,omitempty"`
		Summary   string   `json:"summary,omitempty"`
	}{Results: []result{}}
	tid, _ := uuid.Parse(req.TenantID)
	home := adintel.RegionFor(req.Country)
	competitors := max(req.Competitors, len(req.Queries))
	for _, q := range req.Queries {
		region := home
		if v := req.Regions[q]; v != "" {
			region = v
		}
		search, domain := q, ""
		if d := ownerDomain(req.Domains, q); d != "" {
			search, domain = d, d
		} else if h.resolver != nil && adintel.NeedsResolve(q) {
			if d, err := h.resolver.Domain(r.Context(), tid, q, req.Country); err != nil {
				h.logger.Info("competitor website not found", zap.String("name", q), zap.Error(err))
			} else if d != "" {
				search, domain = d, d
			}
		}
		ads, err := h.searcher.Search(r.Context(), req.TenantID, search, region, competitors)
		if errors.Is(err, adintel.ErrQuota) {
			out.QuotaUsed = true
			break
		}
		if errors.Is(err, adintel.ErrTenantShare) {
			// Later queries may still be cached, which is free; uncached ones stop here too.
			out.ShareUsed = true
			continue
		}
		res := result{Query: q, Domain: domain, Region: region}
		if err != nil {
			h.logger.Warn("competitor scan failed", zap.String("tenant", req.TenantID), zap.Error(err))
			res.Error = err.Error()
		} else {
			if len(ads) > 10 {
				ads = ads[:10]
			}
			res.Ads = ads
		}
		out.Results = append(out.Results, res)
	}
	if h.decider != nil {
		var all []*adintel.Ad
		for i := range out.Results {
			for j := range out.Results[i].Ads {
				all = append(all, &out.Results[i].Ads[j])
			}
		}
		if h.searcher.TagWinners(r.Context(), h.decider, req.TenantID, req.Brand, all) > 0 {
			var tagged []adintel.Ad
			for _, a := range all {
				if a.Tags != nil {
					tagged = append(tagged, *a)
				}
			}
			out.Summary = adintel.Summarize(r.Context(), h.models, h.searcher.SummaryClass(r.Context()), tagged)
		}
	}
	writeJSON(w, http.StatusOK, out)
}

// ownerDomain is the website the owner set for a competitor name, matched without case.
func ownerDomain(domains map[string]string, name string) string {
	for k, v := range domains {
		if strings.EqualFold(strings.TrimSpace(k), strings.TrimSpace(name)) {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

// Quota handles GET /api/v1/internal/adintel/quota?tenant_id=&competitors= (S2S, the research
// page): this month's scan and details budgets for the tenant, read from the counters without a
// search.
func (h *AdIntelHandler) Quota(w http.ResponseWriter, r *http.Request) {
	tid := r.URL.Query().Get("tenant_id")
	if _, err := uuid.Parse(tid); err != nil {
		writeError(w, http.StatusBadRequest, "tenant_id must be a UUID")
		return
	}
	competitors, _ := strconv.Atoi(r.URL.Query().Get("competitors"))
	writeJSON(w, http.StatusOK, h.searcher.Quota(r.Context(), tid, competitors))
}
