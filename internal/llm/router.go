package llm

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/bengobox/marketflow-ai/internal/ai"
	"github.com/bengobox/marketflow-ai/internal/breaker"
	"go.uber.org/zap"
)

// Models are a provider's configured model names, used to resolve the aliases.
type Models struct {
	Main     string
	Fallback string
	Router   string
	Premium  string
}

// Provider is a resolved provider: a client plus its configured models.
type Provider struct {
	Client ai.ChatClient
	Models Models
	// Loaded reports whether the model is in memory now. Only our own model service has it; nil
	// means always ready.
	Loaded func(ctx context.Context, model string) bool
}

// ProviderSource resolves providers by name (groq, ollama, openai, anthropic).
// ok is false when the provider is not configured, and the router skips it.
type ProviderSource interface {
	Provider(ctx context.Context, name string) (Provider, bool)
}

// PolicySource returns the stored routing policy JSON (empty when none is saved).
type PolicySource func(ctx context.Context) (string, error)

// ErrNoTarget is returned when no target of a class could be tried.
var ErrNoTarget = errors.New("llm: no configured model for this class")

const (
	breakerFailures = 3
	breakerCooldown = 60 * time.Second
	// authCooldown keeps a provider whose key was rejected out of the way longer:
	// retrying it within a minute cannot succeed.
	authCooldown = 10 * time.Minute
	policyTTL    = 5 * time.Minute
	// policyRetry is the wait after a policy read that failed (marketflow-api starting or down).
	policyRetry = 15 * time.Second
)

// firstTokenTimeout is how long a stream may stay silent after connecting
// before the router gives up on it and opens the next target.
var firstTokenTimeout = 15 * time.Second

// Our own local model is free but slow under load. While another target follows it, a chat waits
// only this long for its first word: on 2026-12-30 a visitor sat through 12 silent seconds after
// the free providers hit their minute limit. The policy can change it
// (step_timeouts_seconds.local_first_token).
//
// A model that is not in memory cannot even start in that time: on 2026-12-31 every try began to
// load it (4.9 GB) and was cancelled after four seconds, so it never once answered. Such a target
// goes behind the others (coldLast).
const (
	localProvider       = "ollama"
	localFirstTokenStep = "local_first_token"
	localFirstToken     = 4 * time.Second
)

// classBudget bounds one Complete call across all of a class's targets, so a
// chain of slow providers never adds up to a stuck request. Callers with a
// shorter deadline keep theirs.
var classBudget = map[Class]time.Duration{
	Nano:        20 * time.Second,
	Standard:    45 * time.Second,
	Premium:     70 * time.Second,
	PremiumPlus: 90 * time.Second,
}

// defaultTargetTimeout applies to targets saved without timeout_seconds.
var defaultTargetTimeout = map[Class]time.Duration{
	Nano:        10 * time.Second,
	Standard:    25 * time.Second,
	Premium:     45 * time.Second,
	PremiumPlus: 75 * time.Second,
}

func targetTimeout(class Class, t Target) time.Duration {
	if t.TimeoutSeconds > 0 {
		return time.Duration(t.TimeoutSeconds) * time.Second
	}
	if d, ok := defaultTargetTimeout[class]; ok {
		return d
	}
	return 30 * time.Second
}

// Router routes calls by class. It is safe for concurrent use.
type Router struct {
	providers ProviderSource
	policySrc PolicySource
	base      Policy
	logger    *zap.Logger

	mu       sync.Mutex
	policy   Policy
	loadedAt time.Time
	br       *breaker.Set // one breaker per provider and model
	nowFn    func() time.Time
	// onCall receives every finished call (the per-tenant cost ledger); nil records nothing.
	onCall func(ctx context.Context, c Call)
	// onNoCredits is told which provider refused a call for lack of credits (SetNoCredits).
	onNoCredits func(provider string)
}

// SetNoCredits sets what runs when a provider refuses a call because its account has no credits
// left. It runs on its own goroutine, so a call never waits for the alert.
func (r *Router) SetNoCredits(f func(provider string)) {
	r.mu.Lock()
	r.onNoCredits = f
	r.mu.Unlock()
}

// Config configures a Router.
type Config struct {
	Providers ProviderSource
	Policy    PolicySource // optional; nil uses the defaults only
	Defaults  Policy
	Logger    *zap.Logger
	// OnCall, when set, receives every finished call with its context (costledger).
	OnCall func(ctx context.Context, c Call)
}

// NewRouter builds a router.
func NewRouter(cfg Config) *Router {
	logger := cfg.Logger
	if logger == nil {
		logger = zap.NewNop()
	}
	r := &Router{
		providers: cfg.Providers,
		policySrc: cfg.Policy,
		base:      cfg.Defaults,
		policy:    cfg.Defaults,
		logger:    logger.Named("llm.router"),
		br:        breaker.New(breakerFailures, breakerCooldown, authCooldown),
		nowFn:     time.Now,
		onCall:    cfg.OnCall,
	}
	r.br.Now = func() time.Time { return r.nowFn() } // one clock, replaceable in tests
	return r
}

// Policy returns the current policy, reloading the stored one at most every five
// minutes. A load or parse failure keeps the last good policy, and a failed load is tried again
// after policyRetry.
func (r *Router) Policy(ctx context.Context) Policy {
	r.mu.Lock()
	fresh := r.policySrc == nil || r.nowFn().Sub(r.loadedAt) < policyTTL
	current := r.policy
	r.mu.Unlock()
	if fresh {
		return current
	}
	raw, err := r.policySrc(ctx)
	next, wait := current, policyTTL
	if err != nil {
		wait = policyRetry
		r.logger.Debug("routing policy load failed, keeping current", zap.Error(err))
	} else if p, perr := ParsePolicy(raw, r.base); perr != nil {
		r.logger.Warn("stored routing policy is invalid, keeping current", zap.Error(perr))
	} else {
		next = p
	}
	r.mu.Lock()
	r.policy = next
	r.loadedAt = r.nowFn().Add(wait - policyTTL)
	r.mu.Unlock()
	return next
}

// usable lists the targets that can serve req, healthy ones first.
func (r *Router) usable(ctx context.Context, class Class, req ai.ChatRequest) []resolvedTarget {
	var out []resolvedTarget
	policy := r.Policy(ctx)
	for _, t := range r.order(policy.Classes[policy.capFreeTurn(ctx, class)]) {
		p, ok := r.resolve(ctx, t)
		if !ok || (t.Provider == "anthropic" && len(req.Tools) > 0) {
			// Tool loops stay on OpenAI-compatible providers: a Claude tool turn would
			// need its thinking blocks replayed, which this message format drops.
			continue
		}
		model := modelFor(t, p)
		if !paidTarget(t) && policy.Prices != nil {
			// Unpriced targets take the price of the model they resolve to.
			pr := policy.PriceFor(t.Provider, model)
			t.InputUSDPerM, t.OutputUSDPerM = pr.In, pr.Out
		}
		out = append(out, resolvedTarget{t: t, p: p, model: model})
	}
	return out
}

type resolvedTarget struct {
	t     Target
	p     Provider
	model string
}

// coldLast is called when the router is about to try targets[i]. When that target's model has to be
// loaded first and others follow it, the not yet tried targets are returned with the ones of that
// provider last, so the caller goes on with the next provider at once. The question is asked only
// here, never while an earlier target still answers.
func coldLast(ctx context.Context, targets []resolvedTarget, i int) []resolvedTarget {
	rt := targets[i]
	if i == len(targets)-1 || rt.p.Loaded == nil || rt.p.Loaded(ctx, rt.model) {
		return targets
	}
	out := append(make([]resolvedTarget, 0, len(targets)), targets[:i]...)
	var cold []resolvedTarget
	for _, t := range targets[i:] {
		if t.t.Provider == rt.t.Provider {
			t.p.Loaded = nil // asked once per call
			cold = append(cold, t)
			continue
		}
		out = append(out, t)
	}
	return append(out, cold...)
}

// Complete runs a non-streaming call on the first healthy target of class. The
// whole call, fallbacks included, stays inside the class budget; each target
// gets its own timeout, and every target but the last fails fast instead of
// waiting out a rate limit.
func (r *Router) Complete(ctx context.Context, class Class, req ai.ChatRequest) (*ai.ChatResponse, Call, error) {
	if budget, ok := classBudget[class]; ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, budget)
		defer cancel()
	}
	targets := r.usable(ctx, class, req)
	if len(targets) == 0 {
		return nil, Call{}, fmt.Errorf("%w: %s", ErrNoTarget, class)
	}
	return r.complete(ctx, class, targets, req)
}

// CompleteOn runs a non-streaming call on the given targets in order instead of a class's, for a
// task that needs one kind of model (the vision reviewer, media/review.go). Unknown or
// unconfigured providers are skipped; breakers, metering and the class budget apply as in Complete.
func (r *Router) CompleteOn(ctx context.Context, class Class, targets []Target, req ai.ChatRequest) (*ai.ChatResponse, Call, error) {
	if budget, ok := classBudget[class]; ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, budget)
		defer cancel()
	}
	policy := r.Policy(ctx)
	var usable []resolvedTarget
	for _, t := range r.order(targets) {
		p, ok := r.resolve(ctx, t)
		if !ok {
			continue
		}
		model := modelFor(t, p)
		if !paidTarget(t) && policy.Prices != nil {
			pr := policy.PriceFor(t.Provider, model)
			t.InputUSDPerM, t.OutputUSDPerM = pr.In, pr.Out
		}
		usable = append(usable, resolvedTarget{t: t, p: p, model: model})
	}
	if len(usable) == 0 {
		return nil, Call{}, fmt.Errorf("%w: %s", ErrNoTarget, class)
	}
	return r.complete(ctx, class, usable, req)
}

// complete tries targets in order until one answers.
func (r *Router) complete(ctx context.Context, class Class, targets []resolvedTarget, req ai.ChatRequest) (*ai.ChatResponse, Call, error) {
	var lastErr error
	for i := 0; i < len(targets); i++ {
		if ctx.Err() != nil {
			break
		}
		targets = coldLast(ctx, targets, i)
		rt := targets[i]
		t := rt.t
		call := Call{Class: class, Provider: t.Provider, Model: rt.model, Paid: paidTarget(t)}
		creq := r.prepare(req, t, call.Model)
		cctx, cancel := context.WithTimeout(ctx, callTimeout(ctx, targetTimeout(class, t)))
		if i < len(targets)-1 {
			cctx = ai.WithFailFast(cctx)
		}
		started := r.nowFn()
		resp, err := rt.p.Client.Chat(cctx, creq)
		cancel()
		if err == nil && (resp == nil || len(resp.Choices) == 0) {
			err = fmt.Errorf("empty response")
		}
		if err != nil {
			lastErr = fmt.Errorf("%s/%s: %w", t.Provider, call.Model, err)
			r.failed(ctx, key(t, call.Model), err)
			metricCalls.WithLabelValues(string(class), t.Provider, call.Model, "error").Inc()
			r.logger.Warn("model call failed, trying next target",
				zap.String("class", string(class)), zap.String("provider", t.Provider),
				zap.String("model", call.Model), zap.Error(err))
			continue
		}
		r.succeed(key(t, call.Model))
		call.Usage = resp.Usage
		call.CostUSD = EstimateUSD(t, resp.Usage)
		call.LatencyMs = r.nowFn().Sub(started).Milliseconds()
		metricCalls.WithLabelValues(string(class), t.Provider, call.Model, "ok").Inc()
		observe(call)
		MeterFrom(ctx).Add(call)
		r.record(ctx, call)
		return resp, call, nil
	}
	if lastErr == nil {
		lastErr = ctx.Err()
	}
	return nil, Call{}, fmt.Errorf("llm: all %s targets failed: %w", class, lastErr)
}

// Stream opens a streaming call on the first healthy target that starts
// answering. A target that connects but sends nothing within firstTokenTimeout
// is abandoned for the next one, so a stalled provider never freezes a chat.
// Streams carry no usage, so only the call count is recorded.
func (r *Router) Stream(ctx context.Context, class Class, req ai.ChatRequest) (<-chan ai.StreamDelta, Call, error) {
	targets := r.usable(ctx, class, req)
	if len(targets) == 0 {
		return nil, Call{}, fmt.Errorf("%w: %s", ErrNoTarget, class)
	}
	var lastErr error
	for i := 0; i < len(targets); i++ {
		if ctx.Err() != nil {
			break
		}
		targets = coldLast(ctx, targets, i)
		rt := targets[i]
		t, model := rt.t, rt.model
		// The attempt context lives as long as the stream; it is cancelled when
		// the stream ends, or right away when the target is abandoned.
		actx, cancel := context.WithCancel(ctx)
		if i < len(targets)-1 {
			actx = ai.WithFailFast(actx)
		}
		wait := firstTokenTimeout
		if d := callTimeout(ctx, targetTimeout(class, t)); d < wait {
			wait = d
		}
		if t.Provider == localProvider && i < len(targets)-1 {
			wait = min(wait, r.Policy(ctx).StepTimeout(localFirstTokenStep, localFirstToken))
		}
		ch, first, err := r.openStream(actx, rt, req, wait)
		if err != nil {
			cancel()
			lastErr = fmt.Errorf("%s/%s: %w", t.Provider, model, err)
			r.failed(ctx, key(t, model), err)
			metricCalls.WithLabelValues(string(class), t.Provider, model, "error").Inc()
			r.logger.Warn("model stream failed, trying next target",
				zap.String("class", string(class)), zap.String("provider", t.Provider),
				zap.String("model", model), zap.Error(err))
			continue
		}
		r.succeed(key(t, model))
		metricCalls.WithLabelValues(string(class), t.Provider, model, "ok").Inc()
		call := Call{Class: class, Provider: t.Provider, Model: model, Paid: paidTarget(t)}
		MeterFrom(ctx).Add(call)
		// Streams carry no usage, so the cost ledger gets an estimate when the stream ends:
		// about four characters a token, prompt and reply (owner, 2026-12-04: every call costed).
		promptChars := 0
		for _, m := range req.Messages {
			promptChars += len(m.Content)
		}
		started := r.nowFn()
		return relayCounted(first, ch, cancel, func(replyChars int) {
			if r.onCall == nil {
				return
			}
			est := call
			est.Usage = ai.Usage{PromptTokens: promptChars / 4, CompletionTokens: replyChars / 4}
			est.Usage.TotalTokens = est.Usage.PromptTokens + est.Usage.CompletionTokens
			est.CostUSD = EstimateUSD(t, est.Usage)
			est.LatencyMs = r.nowFn().Sub(started).Milliseconds()
			r.onCall(ctx, est)
		}), call, nil
	}
	if lastErr == nil {
		lastErr = ctx.Err()
	}
	return nil, Call{}, fmt.Errorf("llm: all %s stream targets failed: %w", class, lastErr)
}

var errNoFirstToken = errors.New("no output before the first-token deadline")

// openStream connects and waits for the first delta, both within wait.
func (r *Router) openStream(ctx context.Context, rt resolvedTarget, req ai.ChatRequest, wait time.Duration) (<-chan ai.StreamDelta, ai.StreamDelta, error) {
	timer := time.NewTimer(wait)
	defer timer.Stop()

	type opened struct {
		ch  <-chan ai.StreamDelta
		err error
	}
	got := make(chan opened, 1)
	go func() {
		ch, err := rt.p.Client.ChatStream(ctx, r.prepare(req, rt.t, rt.model))
		got <- opened{ch, err}
	}()
	var ch <-chan ai.StreamDelta
	select {
	case o := <-got:
		if o.err != nil {
			return nil, ai.StreamDelta{}, o.err
		}
		ch = o.ch
	case <-timer.C:
		return nil, ai.StreamDelta{}, errNoFirstToken
	case <-ctx.Done():
		return nil, ai.StreamDelta{}, ctx.Err()
	}
	select {
	case d, ok := <-ch:
		if !ok {
			return nil, ai.StreamDelta{}, fmt.Errorf("stream closed before any output")
		}
		return ch, d, nil
	case <-timer.C:
		return nil, ai.StreamDelta{}, errNoFirstToken
	case <-ctx.Done():
		return nil, ai.StreamDelta{}, ctx.Err()
	}
}

// relay hands the caller the first delta and the rest of the stream, and
// releases the attempt context when the stream ends.
func relay(first ai.StreamDelta, src <-chan ai.StreamDelta, done context.CancelFunc) <-chan ai.StreamDelta {
	return relayCounted(first, src, done, nil)
}

// relayCounted is relay that reports the characters streamed when the stream ends (ended may
// be nil).
func relayCounted(first ai.StreamDelta, src <-chan ai.StreamDelta, done context.CancelFunc, ended func(chars int)) <-chan ai.StreamDelta {
	out := make(chan ai.StreamDelta, 100)
	go func() {
		chars := len(first.Content)
		defer func() {
			if ended != nil {
				ended(chars)
			}
		}()
		defer done()
		defer close(out)
		out <- first
		if first.Done {
			return
		}
		for d := range src {
			chars += len(d.Content)
			out <- d
		}
	}()
	return out
}

// Client returns an ai.ChatClient bound to class, for code written against a
// single client (the agent loop, CRM tools, the task executor). The request's
// Model field is ignored; the policy picks the model.
func (r *Router) Client(class Class) ai.ChatClient {
	return &boundClient{r: r, class: class}
}

type boundClient struct {
	r     *Router
	class Class
}

func (b *boundClient) Chat(ctx context.Context, req ai.ChatRequest) (*ai.ChatResponse, error) {
	resp, _, err := b.r.Complete(ctx, b.class, req)
	return resp, err
}

func (b *boundClient) ChatStream(ctx context.Context, req ai.ChatRequest) (<-chan ai.StreamDelta, error) {
	ch, _, err := b.r.Stream(ctx, b.class, req)
	return ch, err
}

func (r *Router) resolve(ctx context.Context, t Target) (Provider, bool) {
	if r.providers == nil {
		return Provider{}, false
	}
	p, ok := r.providers.Provider(ctx, t.Provider)
	if !ok || p.Client == nil || modelFor(t, p) == "" {
		return Provider{}, false
	}
	return p, true
}

func (r *Router) prepare(req ai.ChatRequest, t Target, model string) ai.ChatRequest {
	out := req
	out.Model = model
	if out.MaxTokens == 0 {
		out.MaxTokens = t.MaxTokens
	}
	if t.Temperature != nil {
		out.Temperature = *t.Temperature
	}
	if t.Effort != "" && out.Effort == "" {
		out.Effort = t.Effort
	}
	if t.Provider != "anthropic" && reasoningModel(model) && out.ReasoningEffort == "" {
		out.ReasoningEffort = firstNonEmpty(t.Effort, "low")
	}
	return out
}

// reasoningModel reports OpenAI-compatible models that think before answering
// and accept reasoning_effort (Groq's openai/gpt-oss, OpenAI's o-series and gpt-5 on).
func reasoningModel(model string) bool {
	return strings.Contains(strings.ToLower(model), "gpt-oss") || ai.IsOpenAIReasoning(model)
}

// order puts targets with a closed breaker first, keeping policy order, and the
// open ones last so a class is never left with nothing to try. When an open
// breaker's cooldown has passed, one caller gets it in the healthy list as the
// half-open probe (internal/breaker).
func (r *Router) order(targets []Target) []Target {
	healthy := make([]Target, 0, len(targets))
	var open []Target
	for _, t := range targets {
		if r.br.Admit(key(t, t.Model)) {
			healthy = append(healthy, t)
		} else {
			open = append(open, t)
		}
	}
	return append(healthy, open...)
}

// failed records a failed attempt; internal/breaker decides what counts.
func (r *Router) failed(parent context.Context, k string, err error) {
	r.br.Failed(k, err, parent.Err() != nil)
	if !ai.NoCredits(err) {
		return
	}
	r.mu.Lock()
	notify := r.onNoCredits
	r.mu.Unlock()
	if provider, _, ok := strings.Cut(k, "|"); ok && notify != nil {
		go notify(provider)
	}
}

func (r *Router) succeed(k string) { r.br.Succeeded(k) }

func modelFor(t Target, p Provider) string {
	switch t.Model {
	case ModelMain:
		return p.Models.Main
	case ModelFallback:
		return firstNonEmpty(p.Models.Fallback, p.Models.Main)
	case ModelRouter:
		return firstNonEmpty(p.Models.Router, p.Models.Fallback, p.Models.Main)
	case ModelPremium:
		return firstNonEmpty(p.Models.Premium, p.Models.Main)
	default:
		return t.Model
	}
}

// key identifies a breaker by provider and the policy's model entry (aliases
// included), so an alias and its resolved name never split one model's state.
func key(t Target, _ string) string { return t.Provider + "|" + t.Model }
