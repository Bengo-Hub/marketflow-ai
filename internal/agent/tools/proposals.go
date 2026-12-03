package tools

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/bengobox/marketflow-ai/internal/agent"
	"github.com/google/uuid"
	"go.uber.org/zap"
)

// Proposal tools (Sprint 20 #83, plan section 4.11): a custom agent may ask for ad work, posts and
// campaign changes, but it never does them. Each call only saves a proposal in marketflow-api
// (POST /api/v1/internal/agents/proposals), which waits until a person with an approving role
// presses Approve in the portal. marketflow-api checks again that the agent may use the tool, that
// the plan allows it and that every id belongs to the business, so the checks here only keep the
// model's arguments small and well formed.

// runIDKey carries the custom agent run a tool call belongs to.
type runIDKey struct{}

// WithRunID marks ctx as part of a custom agent run (POST /api/v1/agent/run).
func WithRunID(ctx context.Context, runID string) context.Context {
	return context.WithValue(ctx, runIDKey{}, runID)
}

// RunIDFrom is the custom agent run of ctx, or "" outside a run (portal chat, WhatsApp).
func RunIDFrom(ctx context.Context) string {
	s, _ := ctx.Value(runIDKey{}).(string)
	return s
}

// ProposalToolNames are the tools that only create a proposal.
var ProposalToolNames = []string{"generate_ad_brief", "generate_script", "render_creative", "schedule_publish",
	"launch_campaign", "pause_campaign"}

// proposalSpec describes one proposal tool: its schema and the check that turns the model's
// arguments into the stored ones plus a one-line summary for the approval card.
type proposalSpec struct {
	name   string
	desc   string
	schema map[string]any
	check  func(a map[string]any) (map[string]any, string, error)
}

// Proposal is one proposal tool.
type Proposal struct {
	spec       proposalSpec
	apiBaseURL string
	apiKey     string
	http       *http.Client
	logger     *zap.Logger
}

func (p *Proposal) Name() string           { return p.spec.name }
func (p *Proposal) Description() string    { return p.spec.desc }
func (p *Proposal) Schema() map[string]any { return p.spec.schema }

// Invoke saves the proposal. A refusal (bad arguments, not a run, the API said no) is returned to
// the model as an error object, so it can tell the owner what it could not propose.
func (p *Proposal) Invoke(ctx context.Context, tenantID uuid.UUID, argsJSON string) (string, error) {
	runID := RunIDFrom(ctx)
	if runID == "" {
		return `{"error":"only a custom agent run can make proposals"}`, nil
	}
	var raw map[string]any
	if err := json.Unmarshal([]byte(argsJSON), &raw); err != nil {
		return `{"error":"the arguments are not valid JSON"}`, nil
	}
	args, summary, err := p.spec.check(raw)
	if err != nil {
		return fmt.Sprintf(`{"error":%q}`, err.Error()), nil
	}
	body, _ := json.Marshal(map[string]any{
		"tenant_id": tenantID.String(), "run_id": runID, "tool": p.spec.name, "args": args, "summary": summary,
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimSuffix(p.apiBaseURL, "/")+"/api/v1/internal/agents/proposals", bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-API-Key", p.apiKey)
	resp, err := p.http.Do(req)
	if err != nil {
		return "", fmt.Errorf("%s: %w", p.spec.name, err)
	}
	defer resp.Body.Close()
	rb, _ := io.ReadAll(io.LimitReader(resp.Body, 16<<10))
	if resp.StatusCode >= 300 {
		// marketflow-api's error envelope: {"error": "<message>", "code": "<code>"}.
		var e struct {
			Error string `json:"error"`
		}
		_ = json.Unmarshal(rb, &e)
		msg := e.Error
		if msg == "" {
			msg = fmt.Sprintf("the proposal was not saved (status %d)", resp.StatusCode)
		}
		p.logger.Info("proposal refused", zap.String("tool", p.spec.name), zap.Int("status", resp.StatusCode))
		return fmt.Sprintf(`{"error":%q}`, msg), nil
	}
	var saved struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(rb, &saved)
	out, _ := json.Marshal(map[string]any{
		"proposal_id": saved.ID, "status": "waiting_for_approval",
		"note": "Saved as a proposal. Nothing has been done yet: a person approves or dismisses it in the portal.",
	})
	return string(out), nil
}

// NewProposalTools builds the six proposal tools.
func NewProposalTools(apiBaseURL, apiKey string, logger *zap.Logger) []agent.Tool {
	out := make([]agent.Tool, 0, len(proposalSpecs))
	for _, s := range proposalSpecs {
		out = append(out, &Proposal{spec: s, apiBaseURL: apiBaseURL, apiKey: apiKey,
			http: serviceHTTP(15 * time.Second), logger: logger.Named("tool." + s.name)})
	}
	return out
}

func str(a map[string]any, k string) string {
	s, _ := a[k].(string)
	return strings.TrimSpace(s)
}

// optText keeps a short free-text field, cut to n runes.
func optText(a map[string]any, k string, n int) string { return trimText(str(a, k), n) }

// reqID reads a required UUID argument.
func reqID(a map[string]any, k string) (string, error) {
	id, err := uuid.Parse(str(a, k))
	if err != nil {
		return "", fmt.Errorf("%s must be an id from an earlier tool result", k)
	}
	return id.String(), nil
}

func oneOf(v string, allowed ...string) bool {
	for _, a := range allowed {
		if v == a {
			return true
		}
	}
	return false
}

var reasonProp = map[string]any{"type": "string", "description": "One sentence for the owner: why you propose this."}

func idProp(what string) map[string]any {
	return map[string]any{"type": "string", "description": what}
}

var proposalSpecs = []proposalSpec{
	{
		name: "generate_ad_brief",
		desc: "Proposes a new ad brief in the Studio for one offering. Nothing is made until a person approves it; approval creates the brief only (free).",
		schema: map[string]any{"type": "object", "properties": map[string]any{
			"title":         map[string]any{"type": "string", "description": "Short brief title"},
			"offering_name": map[string]any{"type": "string", "description": "The product, service or course, as named in the catalogue"},
			"offering_type": map[string]any{"type": "string", "description": "product | service | course | brand"},
			"objective":     map[string]any{"type": "string", "description": "sales | leads | awareness | traffic"},
			"language":      map[string]any{"type": "string", "description": "en | sw"},
			"audience":      map[string]any{"type": "string", "description": "Who the ad is for"},
			"reason":        reasonProp,
		}, "required": []string{"title", "offering_name"}},
		check: func(a map[string]any) (map[string]any, string, error) {
			title, name := optText(a, "title", 160), optText(a, "offering_name", 160)
			if title == "" || name == "" {
				return nil, "", fmt.Errorf("title and offering_name are required")
			}
			out := map[string]any{"title": title, "offering_name": name, "reason": optText(a, "reason", 300)}
			if t := strings.ToLower(str(a, "offering_type")); t != "" {
				if !oneOf(t, "product", "service", "course", "brand") {
					return nil, "", fmt.Errorf("offering_type must be product, service, course or brand")
				}
				out["offering_type"] = t
			}
			if o := strings.ToLower(str(a, "objective")); o != "" {
				if !oneOf(o, "sales", "leads", "awareness", "traffic") {
					return nil, "", fmt.Errorf("objective must be sales, leads, awareness or traffic")
				}
				out["objective"] = o
			}
			if l := strings.ToLower(str(a, "language")); l != "" {
				if !oneOf(l, "en", "sw", "mix") {
					return nil, "", fmt.Errorf("language must be en, sw or mix")
				}
				out["language"] = l
			}
			if au := optText(a, "audience", 300); au != "" {
				out["audience"] = au
			}
			return out, "Make an ad brief: " + title + " (" + name + ")", nil
		},
	},
	{
		name: "generate_script",
		desc: "Proposes writing a video ad script for an existing brief. It costs AI credits only after a person approves it.",
		schema: map[string]any{"type": "object", "properties": map[string]any{
			"brief_id":   idProp("The brief's id"),
			"video_kind": map[string]any{"type": "string", "description": "template | presenter | presenter_premium (default template)"},
			"reason":     reasonProp,
		}, "required": []string{"brief_id"}},
		check: func(a map[string]any) (map[string]any, string, error) {
			id, err := reqID(a, "brief_id")
			if err != nil {
				return nil, "", err
			}
			kind := strings.ToLower(str(a, "video_kind"))
			if kind == "" {
				kind = "template"
			}
			if !oneOf(kind, "template", "presenter", "presenter_premium") {
				return nil, "", fmt.Errorf("video_kind must be template, presenter or presenter_premium")
			}
			return map[string]any{"brief_id": id, "video_kind": kind, "reason": optText(a, "reason", 300)},
				"Write a " + strings.ReplaceAll(kind, "_", " ") + " video script for a brief", nil
		},
	},
	{
		name: "render_creative",
		desc: "Proposes rendering an approved script into a video. The person finishes it in the Studio, where the render's plan and credits are shown before anything is spent.",
		schema: map[string]any{"type": "object", "properties": map[string]any{
			"version_id": idProp("The script version's id"),
			"reason":     reasonProp,
		}, "required": []string{"version_id"}},
		check: func(a map[string]any) (map[string]any, string, error) {
			id, err := reqID(a, "version_id")
			if err != nil {
				return nil, "", err
			}
			return map[string]any{"version_id": id, "reason": optText(a, "reason", 300)}, "Render a video from a script", nil
		},
	},
	{
		name: "schedule_publish",
		desc: "Proposes posting a finished ad to the business's connected pages. The person picks the pages and time in the Studio before anything is posted.",
		schema: map[string]any{"type": "object", "properties": map[string]any{
			"version_id": idProp("The finished ad's id"),
			"platforms":  map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "facebook | instagram | tiktok | youtube"},
			"when":       map[string]any{"type": "string", "description": "Suggested time, RFC 3339 (optional)"},
			"caption":    map[string]any{"type": "string", "description": "Suggested caption (optional)"},
			"reason":     reasonProp,
		}, "required": []string{"version_id"}},
		check: func(a map[string]any) (map[string]any, string, error) {
			id, err := reqID(a, "version_id")
			if err != nil {
				return nil, "", err
			}
			out := map[string]any{"version_id": id, "reason": optText(a, "reason", 300)}
			if list, ok := a["platforms"].([]any); ok {
				var ps []string
				for _, v := range list {
					s, _ := v.(string)
					s = strings.ToLower(strings.TrimSpace(s))
					if !oneOf(s, "facebook", "instagram", "tiktok", "youtube") {
						return nil, "", fmt.Errorf("platforms may be facebook, instagram, tiktok or youtube")
					}
					ps = append(ps, s)
				}
				if len(ps) > 0 {
					out["platforms"] = ps
				}
			}
			if w := str(a, "when"); w != "" {
				t, err := time.Parse(time.RFC3339, w)
				if err != nil {
					return nil, "", fmt.Errorf("when must be an RFC 3339 time")
				}
				out["when"] = t.UTC().Format(time.RFC3339)
			}
			if c := optText(a, "caption", 2000); c != "" {
				out["caption"] = c
			}
			return out, "Post a finished ad", nil
		},
	},
	{
		name: "launch_campaign",
		desc: "Proposes launching a draft campaign. The person launches it from the campaign page, where the budget, funding and platform checks run first.",
		schema: map[string]any{"type": "object", "properties": map[string]any{
			"campaign_id": idProp("The draft campaign's id"),
			"reason":      reasonProp,
		}, "required": []string{"campaign_id"}},
		check: func(a map[string]any) (map[string]any, string, error) {
			id, err := reqID(a, "campaign_id")
			if err != nil {
				return nil, "", err
			}
			return map[string]any{"campaign_id": id, "reason": optText(a, "reason", 300)}, "Launch a campaign", nil
		},
	},
	{
		name: "pause_campaign",
		desc: "Proposes pausing a running campaign, for example when its cost per lead is too high. It is paused only after a person approves.",
		schema: map[string]any{"type": "object", "properties": map[string]any{
			"campaign_id": idProp("The campaign's id"),
			"reason":      reasonProp,
		}, "required": []string{"campaign_id", "reason"}},
		check: func(a map[string]any) (map[string]any, string, error) {
			id, err := reqID(a, "campaign_id")
			if err != nil {
				return nil, "", err
			}
			return map[string]any{"campaign_id": id, "reason": optText(a, "reason", 300)}, "Pause a campaign", nil
		},
	},
}

// GetCampaignInsights reads the business's campaigns with their spend, leads and cost per lead
// from marketflow-api (GET /api/v1/internal/agents/campaign-insights). It is read only, so every
// plan may use it.
type GetCampaignInsights struct {
	apiBaseURL string
	apiKey     string
	http       *http.Client
	logger     *zap.Logger
}

func NewGetCampaignInsights(apiBaseURL, apiKey string, logger *zap.Logger) *GetCampaignInsights {
	return &GetCampaignInsights{apiBaseURL: apiBaseURL, apiKey: apiKey, http: serviceHTTP(15 * time.Second),
		logger: logger.Named("tool.get_campaign_insights")}
}

func (*GetCampaignInsights) Name() string { return "get_campaign_insights" }
func (*GetCampaignInsights) Description() string {
	return "Reads the business's campaigns for the last days: status, spend, leads and cost per lead. Read only."
}
func (*GetCampaignInsights) Schema() map[string]any {
	return map[string]any{"type": "object", "properties": map[string]any{
		"days": map[string]any{"type": "integer", "description": "How many days back, 1 to 90 (default 30)"},
	}}
}

func (t *GetCampaignInsights) Invoke(ctx context.Context, tenantID uuid.UUID, argsJSON string) (string, error) {
	var a struct {
		Days int `json:"days"`
	}
	_ = json.Unmarshal([]byte(argsJSON), &a)
	if a.Days <= 0 || a.Days > 90 {
		a.Days = 30
	}
	q := url.Values{"tenant_id": {tenantID.String()}, "days": {strconv.Itoa(a.Days)}}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet,
		strings.TrimSuffix(t.apiBaseURL, "/")+"/api/v1/internal/agents/campaign-insights?"+q.Encode(), nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("X-API-Key", t.apiKey)
	resp, err := t.http.Do(req)
	if err != nil {
		return "", fmt.Errorf("get_campaign_insights: %w", err)
	}
	defer resp.Body.Close()
	rb, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if resp.StatusCode >= 300 {
		return fmt.Sprintf(`{"error":"campaign figures are not available (status %d)"}`, resp.StatusCode), nil
	}
	return string(rb), nil
}
