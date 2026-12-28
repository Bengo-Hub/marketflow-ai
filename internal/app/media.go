package app

import (
	"context"
	"encoding/json"
	"os"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/bengobox/marketflow-ai/internal/ai"
	"github.com/bengobox/marketflow-ai/internal/httpapi/handlers"
	"github.com/bengobox/marketflow-ai/internal/llm"
	"github.com/bengobox/marketflow-ai/internal/media"
	"github.com/bengobox/marketflow-ai/internal/providers"
	"go.uber.org/zap"
)

// mediaKeyEnv names the local-development fallbacks (marketflow-ai .env, never
// committed). Production keys are platform ProviderSettings media/<provider>,
// key api_key, saved on /platform/providers.
var mediaKeyEnv = map[string][]string{
	"fal":        {"MF_FAL_API_KEY", "FAL_KEY"},
	"higgsfield": {"MF_HIGGSFIELD_API_KEY"},
	"elevenlabs": {"MF_ELEVEN_LABS_API_KEY", "ELEVENLABS_API_KEY"},
	"creatomate": {"MF_CREATOMATE_API_KEY"},
}

// splitList reads a comma-separated setting, dropping empty items.
func splitList(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// mediaKeySource resolves a provider's key from platform settings, falling back
// to the environment. Each provider's answer is reused for a minute, and a
// failed lookup keeps the last good key, so a settings or Redis hiccup never
// stalls a render.
func mediaKeySource(resolver *providers.Resolver) media.KeySource {
	type entry struct {
		key string
		at  time.Time
	}
	var (
		mu    sync.Mutex
		cache = map[string]entry{}
	)
	return func(ctx context.Context, provider string) string {
		mu.Lock()
		e, ok := cache[provider]
		mu.Unlock()
		if ok && time.Since(e.at) < time.Minute {
			return e.key
		}
		key := ""
		if resolver != nil {
			rctx, cancel := context.WithTimeout(ctx, 2*time.Second)
			settings, err := resolver.ResolveRaw(rctx, "media", provider)
			cancel()
			if err != nil && ok {
				key = e.key // keep the last good key through a lookup failure
			} else if err == nil {
				key = strings.TrimSpace(settings["api_key"])
			}
		}
		if key == "" {
			for _, name := range mediaKeyEnv[provider] {
				if v := strings.TrimSpace(os.Getenv(name)); v != "" {
					key = v
					break
				}
			}
		}
		mu.Lock()
		cache[provider] = entry{key: key, at: time.Now()}
		mu.Unlock()
		return key
	}
}

// higgsfieldWebhookSecrets reads the Standard Webhooks signing secret saved on the
// media/higgsfield provider setting (webhook_secret, "whsec_..."), falling back to
// MF_HIGGSFIELD_WEBHOOK_SECRET locally. A second secret (webhook_secret_previous) covers a
// rotation. The answer is reused for a minute, and a failed lookup keeps the last good one.
func higgsfieldWebhookSecrets(resolver *providers.Resolver) func(ctx context.Context) []string {
	var (
		mu   sync.Mutex
		last []string
		at   time.Time
	)
	return func(ctx context.Context) []string {
		mu.Lock()
		defer mu.Unlock()
		if !at.IsZero() && time.Since(at) < time.Minute {
			return last
		}
		var list []string
		ok := false
		if resolver != nil {
			rctx, cancel := context.WithTimeout(ctx, 2*time.Second)
			settings, err := resolver.ResolveRaw(rctx, "media", "higgsfield")
			cancel()
			if err == nil {
				ok = true
				for _, k := range []string{"webhook_secret", "webhook_secret_previous"} {
					if v := strings.TrimSpace(settings[k]); strings.HasPrefix(v, "whsec_") {
						list = append(list, v)
					}
				}
			}
		}
		if len(list) == 0 {
			if v := strings.TrimSpace(os.Getenv("MF_HIGGSFIELD_WEBHOOK_SECRET")); strings.HasPrefix(v, "whsec_") {
				list = append(list, v)
				ok = true
			}
		}
		if ok || at.IsZero() {
			last, at = list, time.Now()
		}
		return last
	}
}

// publicBaseURL is where providers reach marketflow-ai (MF_PUBLIC_URL); in the cluster it
// defaults to the public ingress host. Locally it is empty, so no webhook is asked for.
func publicBaseURL() string {
	if v := strings.TrimRight(strings.TrimSpace(os.Getenv("MF_PUBLIC_URL")), "/"); v != "" {
		return v
	}
	if os.Getenv("KUBERNETES_SERVICE_HOST") != "" {
		return "https://marketflowai.codevertexafrica.com"
	}
	return ""
}

// mediaRouteModelSource reads the media route models (ProviderSetting platform / media / routes,
// keys media.route.*, edited on Platform > Providers), reused for a minute. A failed lookup keeps
// the last good settings, and with none every route keeps its default. The values are checked on
// every read against fal's model list (catalog), which loads in the background, so a list that
// arrives later still catches a bad id; a refused id runs the route's default and is logged.
func mediaRouteModelSource(resolver *providers.Resolver, catalog *media.FalCatalog, logger *zap.Logger) media.RouteModelSource {
	var (
		mu   sync.Mutex
		last = map[string]string{}
		at   time.Time
	)
	return func(ctx context.Context) media.RouteModels {
		mu.Lock()
		if resolver != nil && time.Since(at) >= time.Minute {
			rctx, cancel := context.WithTimeout(ctx, 2*time.Second)
			settings, err := resolver.ResolveRaw(rctx, "media", "routes")
			cancel()
			at = time.Now()
			if err == nil {
				last = settings
			} else {
				logger.Warn("media route settings unavailable; keeping the last ones", zap.Error(err))
			}
		}
		settings := last
		mu.Unlock()
		return media.RouteModelsFromSettings(settings, catalog, logger)
	}
}

// mediaPolicySource reads the routing policy from platform settings (ProviderSetting platform /
// media / routing: prefer, premium_for_exempt, premium_budget_usd), reused for a minute. A failed
// lookup keeps the last good policy, and with none the code defaults (the bake-off evidence) hold.
func mediaPolicySource(resolver *providers.Resolver) media.PolicySource {
	var (
		mu   sync.Mutex
		last = media.DefaultRoutePolicy()
		at   time.Time
	)
	return func(ctx context.Context) media.RoutePolicy {
		mu.Lock()
		defer mu.Unlock()
		if resolver == nil || time.Since(at) < time.Minute {
			return last
		}
		rctx, cancel := context.WithTimeout(ctx, 2*time.Second)
		settings, err := resolver.ResolveRaw(rctx, "media", "routing")
		cancel()
		at = time.Now()
		if err == nil {
			last = media.PolicyFromSettings(settings)
		}
		return last
	}
}

// defaultReviewTargets are the vision models the self-review tries when ProviderSetting platform /
// media / review sets no "targets", and the fallbacks after the ones it sets: Google Gemini 3.8
// Flash (the platform's ai_llm/gemini row; free tier, reads images), Groq's Llama 4 Scout, then
// Anthropic's Haiku. Change the setting, not this.
var defaultReviewTargets = []llm.Target{
	// Groq's Llama 4 Scout was retired (404, 2026-11-24) and Groq lists no vision model now. An
	// older Gemini Flash is a separate capacity pool when the newest one answers 503 "high demand".
	{Provider: "gemini", Model: "gemini-3.8-flash", MaxTokens: 1500},
	{Provider: "gemini", Model: "gemini-3.7-flash", MaxTokens: 1500},
	{Provider: "openrouter", Model: "google/gemma-4-31b-it:free", MaxTokens: 1500},
	{Provider: "anthropic", Model: "claude-haiku-5-5", MaxTokens: 1500},
}

// reviewTargets are the configured targets, then every default not already listed, so a free tier
// that is rate limited or a provider without credit never leaves the review with nothing to try
// (owner, 2026-11-24).
func reviewTargets(raw string) []llm.Target {
	return visionTargets(raw, reviewTargetSeconds)
}

// documentTargetSeconds caps one model's turn on a document: writing out a page of rows takes
// longer than a review's verdict, and the 20 s cap stopped a full statement photo halfway.
const documentTargetSeconds = 55

// documentTargets are the vision models that may read a tenant's financial papers: never a free
// one, because free tiers may keep what they are sent, and for a PDF only Anthropic, the one
// provider that takes a PDF as it is.
func documentTargets(raw string, isPDF bool) []llm.Target {
	var out []llm.Target
	for _, t := range visionTargets(raw, documentTargetSeconds) {
		if strings.HasSuffix(t.Model, ":free") || (isPDF && t.Provider != "anthropic") {
			continue
		}
		out = append(out, t)
	}
	return out
}

// visionTargets is the list behind reviewTargets and documentTargets, each model given at most
// maxSeconds.
func visionTargets(raw string, maxSeconds int) []llm.Target {
	var list []llm.Target
	if raw != "" {
		_ = json.Unmarshal([]byte(raw), &list)
	}
	seen := map[string]bool{}
	var paid, free []llm.Target
	for _, t := range append(list, defaultReviewTargets...) {
		k := t.Provider + "/" + t.Model
		if t.Provider == "" || t.Model == "" || seen[k] {
			continue
		}
		seen[k] = true
		// Each model gets a fair share of the review's time: one that hangs (gemini-3.7-flash took
		// its whole 30 s on 2026-12-05) never leaves the next one nothing.
		if t.TimeoutSeconds <= 0 || t.TimeoutSeconds > maxSeconds {
			t.TimeoutSeconds = maxSeconds
		}
		if strings.HasSuffix(t.Model, ":free") {
			free = append(free, t)
		} else {
			paid = append(paid, t)
		}
	}
	// Paid models first, free ones last (owner, 2026-12-05): every hadia video review was skipped
	// because the free models used up the time before Claude Haiku was reached.
	// Anthropic first among the paid models (owner, 2026-12-05: the Claude credit is paid for and
	// it answered reliably while both Gemini Flash models timed out on eight frames).
	sort.SliceStable(paid, func(i, j int) bool { return paid[i].Provider == "anthropic" && paid[j].Provider != "anthropic" })
	return append(paid, free...)
}

// documentVision reads document photos and scanned PDFs for treasury (POST
// /internal/documents/extract). Its models come from ProviderSetting platform / documents /
// extract ("targets", the same JSON list as the media review), re-read at most once a minute, with
// the review's vision models as the fallback in the same order (see documentTargets). An answer
// that ran into the token limit is handlers.ErrReplyCut: half a statement is never returned.
func documentVision(resolver *providers.Resolver, router *llm.Router) func(ctx context.Context, system, user string, images []string) (string, string, float64, error) {
	if router == nil {
		return nil
	}
	var (
		mu  sync.Mutex
		raw string
		at  time.Time
	)
	setting := func(ctx context.Context) string {
		mu.Lock()
		defer mu.Unlock()
		if resolver != nil && time.Since(at) >= time.Minute {
			rctx, cancel := context.WithTimeout(ctx, 2*time.Second)
			m, err := resolver.ResolveRaw(rctx, "documents", "extract")
			cancel()
			at = time.Now()
			if err == nil {
				raw = m["targets"]
			}
		}
		return raw
	}
	return func(ctx context.Context, system, user string, images []string) (string, string, float64, error) {
		isPDF := len(images) > 0 && strings.HasPrefix(images[0], ai.PDFDataURL)
		resp, c, err := router.CompleteOn(ctx, llm.Premium, documentTargets(setting(ctx), isPDF), ai.ChatRequest{
			Messages:    []ai.Message{{Role: "system", Content: system}, {Role: "user", Content: user, Images: images}},
			Temperature: 0, MaxTokens: 8000, ResponseFormat: ai.JSONObject,
		})
		if err != nil {
			return "", "", 0, err
		}
		// Anthropic says max_tokens, OpenAI-compatible providers say length.
		if f := resp.Choices[0].Finish; f == "max_tokens" || f == "length" {
			return "", c.Provider + "/" + c.Model, c.CostUSD, handlers.ErrReplyCut
		}
		return resp.Choices[0].Message.Content, c.Provider + "/" + c.Model, c.CostUSD, nil
	}
}

// posterReader reads a finished poster before it is made to move (media/finished.go): the review's
// vision models, Gemini first because it is trained to answer with the place of things in a picture.
func posterReader(router *llm.Router) media.VisionCall {
	if router == nil {
		return nil
	}
	return func(ctx context.Context, system, user string, images []string) (string, string, float64, error) {
		targets := reviewTargets("")
		sort.SliceStable(targets, func(i, j int) bool { return targets[i].Provider == "gemini" && targets[j].Provider != "gemini" })
		resp, c, err := router.CompleteOn(ctx, llm.Premium, targets, ai.ChatRequest{
			Messages:    []ai.Message{{Role: "system", Content: system}, {Role: "user", Content: user, Images: images}},
			Temperature: 0.2, MaxTokens: 1500, ResponseFormat: ai.JSONObject,
		})
		if err != nil {
			return "", "", 0, err
		}
		return resp.Choices[0].Message.Content, c.Provider + "/" + c.Model, c.CostUSD, nil
	}
}

// reviewTargetSeconds caps one model's turn in a review call.
const reviewTargetSeconds = 20

// mediaReviewer wires the self-review: its settings from ProviderSetting platform / media / review
// (reused for a minute, the last good copy kept on a failed read) and its model call through the
// LLM router on the configured vision targets.
func mediaReviewer(resolver *providers.Resolver, router *llm.Router) *media.Reviewer {
	if router == nil {
		return nil
	}
	var (
		mu   sync.Mutex
		last = media.DefaultReviewSettings()
		at   time.Time
	)
	settings := func(ctx context.Context) media.ReviewSettings {
		mu.Lock()
		defer mu.Unlock()
		if resolver == nil || time.Since(at) < time.Minute {
			return last
		}
		rctx, cancel := context.WithTimeout(ctx, 2*time.Second)
		raw, err := resolver.ResolveRaw(rctx, "media", "review")
		cancel()
		at = time.Now()
		if err == nil {
			last = media.ReviewSettingsFromMap(raw)
		}
		return last
	}
	call := func(ctx context.Context, system, user string, images []string) (string, string, float64, error) {
		targets := reviewTargets(settings(ctx).Targets)
		// Premium's longer budget: a review carries up to eight frames, and with one model busy (503)
		// and one slow, the standard budget ran out before a working model was tried (2026-12-05).
		// Standard, not Nano: a call carrying images needs more than Nano's 10 s per target and
		// 20 s in all (gemini-3.8-flash timed out there, 2026-11-24).
		resp, c, err := router.CompleteOn(ctx, llm.Premium, targets, ai.ChatRequest{
			Messages: []ai.Message{{Role: "system", Content: system}, {Role: "user", Content: user, Images: images}},
			// 1500 and a JSON object reply: at 600 a verdict listing several issues was cut before its
			// closing brace, every review read as "no JSON" and was skipped (2026-12-04 posters).
			Temperature: 0.1, MaxTokens: 1500, ResponseFormat: ai.JSONObject,
		})
		if err != nil {
			return "", "", 0, err
		}
		return resp.Choices[0].Message.Content, c.Provider + "/" + c.Model, c.CostUSD, nil
	}
	return media.NewReviewer(call, settings)
}
