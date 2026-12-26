package media

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"go.uber.org/zap"
)

// CapVoice reads an ad's script aloud.
const CapVoice Capability = "voice"

// VoiceRoutes price per 1,000 characters (docs/integrations/video-generation-providers.md
// section 5). ElevenLabs direct is a subscription, so it is eligible only on a
// paid plan: the free plan's output may not be used commercially.
//
// ElevenLabs direct is always tried first (owner, 2026-11-28): only it reads library and cloned
// voices and returns exact word timings. fal's ElevenLabs routes are fallbacks, matched by tier
// (eleven-v4 for premium, eleven-v4-turbo for standard), for when ElevenLabs is down, out of
// credit, has no valid key or its breaker is open. Their model ids follow the media/routes
// settings (route_models.go); the prices are fal's for the defaults.
var VoiceRoutes = []Route{
	{Key: "elevenlabs/eleven-v4-turbo", Provider: "elevenlabs", Capability: CapVoice, PriceUSD: 0.04, Quality: 4, Timeout: time.Minute},
	{Key: falVoiceTurboRoute, Provider: "fal", Capability: CapVoice, PriceUSD: 0.04, Quality: 4, PAYG: true, Timeout: 90 * time.Second, Fallback: true},
	{Key: falVoiceRoute, Provider: "fal", Capability: CapVoice, PriceUSD: 0.08, Quality: 4.8, PAYG: true, Timeout: 90 * time.Second, Fallback: true, MinTier: TierPremium},
	{Key: "elevenlabs/eleven-v4", Provider: "elevenlabs", Capability: CapVoice, PriceUSD: 0.08, Quality: 4.8, Timeout: time.Minute, MinTier: TierPremium},
	// Seed Audio 1.5 on fal is the last voice fallback (owner, 2026-12-05). fal bills it at USD 0.15
	// a minute of audio; my trial read about 15 characters a second, so 1,000 characters are about
	// 66 s, priced here at USD 0.17 per 1,000 characters. Dearer than both fal ElevenLabs routes, it
	// scores below them, so it runs only when every ElevenLabs route has failed or is unavailable.
	{Key: seedVoiceRoute, Provider: "fal", Capability: CapVoice, PriceUSD: 0.17, Quality: 4, PAYG: true, Timeout: 90 * time.Second, Fallback: true},
}

// fal's ElevenLabs routes read premade voices only (falVoiceFor). Until 2026-11-28 there was
// one, fal/elevenlabs-v3 (fal-ai/elevenlabs/tts/eleven-v3, USD 0.10 per 1,000 characters).
const (
	falVoiceRoute      = "fal/elevenlabs-v4"
	falVoiceTurboRoute = "fal/elevenlabs-v4-turbo"
	// seedVoiceRoute is ByteDance's Seed Audio 1.5 on fal: no voice ids, the voice is described in
	// the prompt, and no word timings.
	seedVoiceRoute = "fal/seed-audio-1.5"
)

// isFalVoice reports whether a voice route runs on fal (none of them reads library voices).
func isFalVoice(key string) bool {
	return key == falVoiceRoute || key == falVoiceTurboRoute || key == seedVoiceRoute
}

// MaxVoiceChars bounds one voice-over (a 60 s ad is about 900 characters).
const MaxVoiceChars = 3000

// VoiceCatalog maps the premade ElevenLabs voices to their ids: the fallback
// after the owner's voice collection (voice_library.go). fal's ElevenLabs route
// takes the name. Premade voices exist on both routes.
var VoiceCatalog = map[string]string{
	"Bella":   "hpp4J3VqNfWAUOO0d1Us", // warm, bright female
	"Sarah":   "EXAVITQu4vr4xnSDxMaL", // mature, reassuring female
	"Matilda": "XrExE9yKIg1WjnnlVkGX", // professional female
	"Alice":   "Xb7hH8MSUJpSbSDYk0k2", // clear British female
	"Brian":   "nPczCjzI2devNBz1zQrb", // deep, comforting male
	"Eric":    "cjVigY5qzO86Huf0OWal", // smooth, trustworthy male
	"Chris":   "iP95p4xoKVk53GoZ742B", // down-to-earth male
	"Daniel":  "onwK4e9ZLuTAKqWW03F9", // steady British male
	"Will":    "bIHbv24MWmeRgasZH58o", // relaxed, optimistic male
}

// premadeGender labels the catalogued premade voices (as described above), so a request for
// a male or a female voice, such as the second voice of a two-voice ad, never lands on a
// premade voice of the other gender.
var premadeGender = map[string]string{
	"Bella": "female", "Sarah": "female", "Matilda": "female", "Alice": "female",
	"Brian": "male", "Eric": "male", "Chris": "male", "Daniel": "male", "Will": "male",
}

// DefaultVoice is the premade voice used when the collection has none that fits.
const DefaultVoice = "Bella"

// AudioStore keeps voice-overs with the draft (public: the presenter route
// fetches the audio by URL).
type AudioStore interface {
	PutAudio(ctx context.Context, tenantID uuid.UUID, versionID, name string, data []byte) (key, url string, err error)
}

// VoiceRequest is one voice-over.
type VoiceRequest struct {
	TenantID  uuid.UUID
	VersionID string
	Name      string // names the file within the version, e.g. "voice" or "scene-2"
	Text      string
	Language  string // en (default) or sw
	Voice     string // a voice id or name (a prefix will do); "" lets the delivery pick the best voice
	Tier      string
	// Delivery is the content kind (DeliveryAd, DeliveryUGC, ...): the voice
	// settings, the direction tag and the traits the chosen voice should have.
	Delivery string
	Prefs    VoicePrefs
	// Brand and BrandSay tell Seed Audio how to say the business name (the tenant's brand_say,
	// owner 2026-12-24); either empty leaves the prompt as it is.
	Brand    string
	BrandSay string
}

// WordTiming places a word in the audio, for captions.
type WordTiming struct {
	Text  string  `json:"text"`
	Start float64 `json:"start"`
	End   float64 `json:"end"`
}

// VoiceResult is the stored voice-over.
type VoiceResult struct {
	URL     string       `json:"url"`
	Key     string       `json:"key"`
	Bytes   int          `json:"bytes"`
	Seconds float64      `json:"seconds"`
	Words   []WordTiming `json:"words"`
	Exact   bool         `json:"exact_timings"` // false when the timings are estimated
	// Timings says where the word timings came from: "provider" (the TTS reply), "scribe" (fal's
	// Scribe v2 speech to text) or "estimated" (spread by word length, re-aligned later).
	Timings string `json:"timings,omitempty"`
	Voice   string `json:"voice"` // the voice that read it
	// SubstitutedFor names the chosen voice when another read it instead: fal's route
	// cannot use the account's library voices, so a premade voice stands in.
	SubstitutedFor string  `json:"substituted_for,omitempty"`
	Characters     int     `json:"characters"`
	Route          string  `json:"route"`
	CostUSD        float64 `json:"cost_usd"`
	Attempts       int     `json:"attempts"`
	// Audio is the stored file's bytes, for the re-alignment of estimated timings.
	Audio []byte `json:"-"`
}

// ElevenLabs API base (tests point it at a fake server).
var elevenBase = "https://api.elevenlabs.io"

// Voices makes voice-overs on the best route with fallbacks.
type Voices struct {
	router   *Router
	keys     KeySource
	store    AudioStore
	queue    *queueClient
	http     *http.Client
	library  *voiceLibrary
	defaults []string // DefaultVoices unless set
	// speakerDefaults are the default voices per gender, best first, used when a voice is
	// asked for by gender (a two-voice ad's speakers); empty keeps defaults
	// (MF_ELEVENLABS_MALE_VOICES, MF_ELEVENLABS_FEMALE_VOICES).
	speakerDefaults map[string][]string
	// overrides change deliveries' settings (MF_VOICE_DELIVERY_SETTINGS).
	overrides map[string]DeliveryOverride
	logger    *zap.Logger
	// models returns the ElevenLabs standard and premium voice models saved in Platform >
	// Providers (voice_model, voice_premium_model, preselected by Sync models); an empty value
	// keeps eleven_v4_turbo or eleven_v4.
	models func(ctx context.Context) (standard, premium string)

	mu    sync.Mutex
	plans map[string]planEntry // ElevenLabs plan per key
}

// WithModels sets where the ElevenLabs voice models come from.
func (v *Voices) WithModels(fn func(ctx context.Context) (standard, premium string)) *Voices {
	v.models = fn
	return v
}

func firstNonEmptyModel(vals ...string) string {
	for _, s := range vals {
		if s = strings.TrimSpace(s); s != "" {
			return s
		}
	}
	return ""
}

type planEntry struct {
	paid bool
	// known is false when the lookup failed; such an entry is retried after planRetry.
	known bool
	at    time.Time
}

// planTTL: a plan changes when the owner upgrades, rarely.
const planTTL = time.Hour

// planRetry is how long a failed plan lookup stands before it is tried again. A failure is
// not a free plan: holding it for the full hour sent every voice to fal's stock voices.
var planRetry = time.Minute

// fresh reports whether the entry still answers for the plan.
func (e planEntry) fresh(now time.Time) bool {
	if e.known {
		return now.Sub(e.at) < planTTL
	}
	return now.Sub(e.at) < planRetry
}

// NewVoices builds the voice pipeline.
func NewVoices(keys KeySource, store AudioStore, logger *zap.Logger) *Voices {
	if logger == nil {
		logger = zap.NewNop()
	}
	return &Voices{router: NewRouter(VoiceRoutes), keys: keys, store: store, queue: newQueueClient(),
		http: &http.Client{Timeout: 90 * time.Second}, library: newVoiceLibrary(""), defaults: DefaultVoices,
		logger: logger.Named("media.voices"), plans: map[string]planEntry{}}
}

// WithCollection names the ElevenLabs voice collection to prefer (default
// DefaultVoiceCollection); a collection id works too.
func (v *Voices) WithCollection(name string) *Voices {
	v.library = newVoiceLibrary(name)
	return v
}

// WithDefaults sets the default voices, best first (ids or name prefixes);
// empty keeps DefaultVoices.
func (v *Voices) WithDefaults(list []string) *Voices {
	if len(list) > 0 {
		v.defaults = list
	}
	return v
}

// WithSpeakerDefaults sets the default voices per gender ("male", "female"), best first (ids or
// name prefixes); a gender without a list uses the general defaults.
func (v *Voices) WithSpeakerDefaults(m map[string][]string) *Voices {
	v.speakerDefaults = m
	return v
}

// Pick is the voice a request would be read in, without making anything: the named voice, or
// the best one for the delivery, gender and accent asked for. ok is false only for a named
// voice that does not exist.
func (v *Voices) Pick(ctx context.Context, req VoiceRequest) (LibraryVoice, bool) {
	lang := req.Language
	if lang == "" {
		lang = "en"
	}
	return pickVoice(v.collection(ctx), v.choice(req), lang, "")
}

// WithDeliveryOverrides sets per-delivery setting overrides; nil keeps the defaults.
func (v *Voices) WithDeliveryOverrides(o map[string]DeliveryOverride) *Voices {
	v.overrides = o
	return v
}

// Delivery is the named delivery (the ad delivery for "" or an unknown key) with its
// configured overrides.
func (v *Voices) Delivery(key string) Delivery {
	d := DeliveryFor(key)
	if o, ok := v.overrides[d.Key]; ok {
		d = o.apply(d)
	}
	return d
}

// List returns the voices the studio offers: the account's (collection first),
// then the catalogued premade ones it lacks.
func (v *Voices) List(ctx context.Context) []LibraryVoice {
	return withPremade(v.collection(ctx))
}

// collection reads the account's voices with the ElevenLabs key, if any.
func (v *Voices) collection(ctx context.Context) []LibraryVoice {
	if v.keys == nil {
		return nil
	}
	return v.library.voices(ctx, v.keys(ctx, "elevenlabs"))
}

// ErrVoiceInput is a request the caller must fix.
var ErrVoiceInput = errors.New("media: invalid voice request")

// Make reads the text aloud and stores the audio.
func (v *Voices) Make(ctx context.Context, req VoiceRequest) (*VoiceResult, error) {
	req.Text = strings.TrimSpace(req.Text)
	n := utf8.RuneCountInString(req.Text)
	if n == 0 || n > MaxVoiceChars {
		return nil, fmt.Errorf("%w: text is 1 to %d characters", ErrVoiceInput, MaxVoiceChars)
	}
	if req.Language == "" {
		req.Language = "en"
	}
	// The Kenyan mix (owner, 2026-12-03) is mostly English with Swahili words dropped in, so it is
	// read as English by the Kenyan voices that lead DefaultVoices (Yna Agalo first), which say
	// the Swahili words naturally; voices and providers know en and sw only.
	if req.Language == LanguageMix {
		req.Language = "en"
	}
	if req.Language != "en" && req.Language != "sw" {
		return nil, fmt.Errorf("%w: language must be en, sw or mix", ErrVoiceInput)
	}
	if req.Delivery != "" {
		if _, ok := Deliveries[req.Delivery]; !ok {
			return nil, fmt.Errorf("%w: unknown delivery %q", ErrVoiceInput, req.Delivery)
		}
	}
	collection := v.collection(ctx)
	if _, ok := pickVoice(collection, v.choice(req), req.Language, ""); !ok {
		return nil, fmt.Errorf("%w: unknown voice %q", ErrVoiceInput, req.Voice)
	}
	if req.Tier == "" {
		req.Tier = TierStandard
	}
	if req.Name == "" {
		req.Name = "voice"
	}
	if v.store == nil {
		return nil, fmt.Errorf("media: object storage is not configured")
	}
	chars := float64(n)
	routes := v.router.Order(CapVoice, req.Tier, func(rt Route) bool { return v.eligible(ctx, rt) && v.covered(rt, chars) })
	var lastErr error
	for i, rt := range routes {
		if ctx.Err() != nil {
			break
		}
		actx, cancel := context.WithTimeout(ctx, rt.Timeout)
		sp, err := v.speak(actx, rt, req, collection)
		cancel()
		if err != nil {
			lastErr = err
			v.router.Failed(rt.Key, err, ctx.Err() != nil)
			v.logger.Warn("voice route failed, trying the next", zap.String("route", rt.Key), zap.Error(err))
			continue
		}
		v.router.Succeeded(rt.Key)
		audio, words, exact, used := sp.audio, sp.words, sp.exact, sp.voice
		seconds := 0.0
		if len(words) > 0 {
			seconds = words[len(words)-1].End
		}
		timings := sp.timings
		if !exact {
			seconds = mp3Seconds(audio)
			words = estimateWords(stripTags(req.Text), seconds)
			timings = "estimated"
		}
		key, url, err := v.store.PutAudio(ctx, req.TenantID, req.VersionID, req.Name, audio)
		if err != nil {
			return nil, fmt.Errorf("media: store voice: %w", err)
		}
		res := &VoiceResult{URL: url, Key: key, Bytes: len(audio), Seconds: seconds, Words: words, Exact: exact, Timings: timings, Voice: used,
			Characters: n, Route: rt.Key, CostUSD: rt.PriceUSD*float64(n)/1000 + sp.extraUSD, Attempts: i + 1, Audio: audio}
		if chosen, ok := pickVoice(collection, v.choice(req), req.Language, ""); ok && isFalVoice(rt.Key) && chosen.Name != used {
			res.SubstitutedFor = chosen.Name
			v.logger.Warn("voice substituted: the direct ElevenLabs route was not available and fal cannot use library voices",
				zap.String("chosen", chosen.Name), zap.String("read_by", used), zap.String("version_id", req.VersionID))
		}
		return res, nil
	}
	if lastErr == nil {
		return nil, ErrNoRoute
	}
	return nil, fmt.Errorf("%w: %w", ErrNoRoute, lastErr)
}

// eligible needs the provider's key, and for ElevenLabs direct a paid plan.
func (v *Voices) eligible(ctx context.Context, rt Route) bool {
	key := v.keys(ctx, rt.Provider)
	if key == "" {
		return false
	}
	if rt.Provider == "elevenlabs" {
		return v.paidPlan(ctx, key)
	}
	return true
}

// covered checks the provider's last balance reading: ElevenLabs counts characters,
// fal counts dollars (PriceUSD is per 1,000 characters).
func (v *Voices) covered(rt Route, chars float64) bool {
	if rt.Provider == "elevenlabs" {
		return providerBalances.Allows(rt.Provider, chars)
	}
	return providerBalances.Allows(rt.Provider, rt.PriceUSD*chars/1000)
}

// paidPlan reads the ElevenLabs subscription tier, cached per key. An unknown plan is not
// used for the direct route, so a lookup failure never produces non-commercial audio; the
// failure is logged with its reason and looked up again after planRetry, since the fallback
// route can only read stock voices.
func (v *Voices) paidPlan(ctx context.Context, key string) bool {
	v.mu.Lock()
	e, ok := v.plans[key]
	v.mu.Unlock()
	if ok && e.fresh(time.Now()) {
		return e.paid
	}
	paid, known, reason := false, false, ""
	rctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(rctx, http.MethodGet, elevenBase+"/v1/user/subscription", nil)
	if err != nil {
		reason = err.Error()
	} else {
		req.Header.Set("xi-api-key", key)
		resp, err := v.http.Do(req)
		switch {
		case err != nil:
			reason = err.Error()
		default:
			var sub struct {
				Tier string `json:"tier"`
			}
			switch {
			case resp.StatusCode != http.StatusOK:
				reason = fmt.Sprintf("status %d (the key may lack user read permission)", resp.StatusCode)
			case json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&sub) != nil || sub.Tier == "":
				reason = "no tier in the reply"
			default:
				known, paid = true, sub.Tier != "free"
				if !paid {
					reason = "the account is on the free plan"
				}
			}
			resp.Body.Close()
		}
	}
	if !paid && v.logger != nil {
		v.logger.Warn("ElevenLabs direct voice route skipped; the fallback reads stock voices only",
			zap.String("reason", reason), zap.Bool("plan_known", known))
	}
	v.mu.Lock()
	v.plans[key] = planEntry{paid: paid, known: known, at: time.Now()}
	v.mu.Unlock()
	return paid
}

// spoken is one route's voice-over: exact reports whether words are real timings (timings says
// from where), voice names the voice that read it and extraUSD is any cost beyond the route's
// price (fal's Scribe v2 for timings).
type spoken struct {
	audio    []byte
	words    []WordTiming
	exact    bool
	timings  string
	voice    string
	extraUSD float64
}

// directModels are the ElevenLabs direct models: the media/routes settings, then the ElevenLabs
// card's legacy voice_model and voice_premium_model, then eleven_v4_turbo and eleven_v4.
func (v *Voices) directModels(ctx context.Context) (standard, premium string) {
	standard, premium = "eleven_v4_turbo", "eleven_v4"
	if v.models != nil {
		s, p := v.models(ctx)
		standard, premium = firstNonEmptyModel(s, standard), firstNonEmptyModel(p, premium)
	}
	m := currentRouteModels(ctx)
	return firstNonEmptyModel(m.VoiceStandard, standard), firstNonEmptyModel(m.VoicePremium, premium)
}

// scribeTimeout bounds the speech to text that times a fal voice-over; past it the timings are
// estimated, so captions never hold up a render.
var scribeTimeout = 30 * time.Second

// speak runs one route.
func (v *Voices) speak(ctx context.Context, rt Route, req VoiceRequest, collection []LibraryVoice) (spoken, error) {
	key := v.keys(ctx, rt.Provider)
	switch {
	case rt.Key == "elevenlabs/eleven-v4-turbo" || rt.Key == "elevenlabs/eleven-v4":
		standard, premium := v.directModels(ctx)
		model := standard
		if rt.Key == "elevenlabs/eleven-v4" {
			model = premium
		}
		voice, ok := pickVoice(collection, v.choice(req), req.Language, model)
		if !ok {
			return spoken{}, fmt.Errorf("%w: unknown voice %q", ErrVoiceInput, req.Voice)
		}
		audio, words, err := v.eleven(ctx, key, model, voice.ID, req)
		return spoken{audio: audio, words: words, exact: err == nil, timings: "provider", voice: voice.Name}, err
	case isFalVoice(rt.Key):
		voice, _ := pickVoice(collection, v.choice(req), req.Language, "")
		name := falVoiceFor(voice)
		d := v.Delivery(req.Delivery)
		var out struct {
			Audio struct {
				URL string `json:"url"`
			} `json:"audio"`
			Timestamps json.RawMessage `json:"timestamps"`
		}
		// fal's ElevenLabs v4 takes stability (and similarity) and the direction tag, and returns
		// timings when asked. Seed Audio takes one prompt that describes the speaker and quotes
		// the lines.
		input := map[string]any{"text": directed(d, req.Text), "voice": name, "language_code": req.Language,
			"stability": d.Settings.Stability, "timestamps": true}
		if rt.Key == seedVoiceRoute {
			name = seedVoiceName(voice)
			input = map[string]any{"prompt": seedVoicePrompt(voice, d, req), "output_format": "mp3"}
		}
		if err := v.queue.run(ctx, falJob(key, falVoiceEndpoint(ctx, rt.Key)), input, &out); err != nil {
			return spoken{}, err
		}
		if out.Audio.URL == "" {
			return spoken{}, &errJobFailed{provider: "fal", status: "completed", detail: "no audio in the result"}
		}
		audio, err := fetchAudio(ctx, v.http, out.Audio.URL, "voice")
		if err != nil {
			return spoken{}, err
		}
		sp := spoken{audio: audio, voice: name}
		if words := falTimings(out.Timestamps); len(words) > 0 {
			sp.words, sp.exact, sp.timings = words, true, "provider"
			return sp, nil
		}
		if currentRouteModels(ctx).TimingsViaScribe {
			sctx, cancel := context.WithTimeout(ctx, scribeTimeout)
			words, err := v.scribe(sctx, key, out.Audio.URL)
			cancel()
			if err == nil && len(words) > 0 {
				sp.words, sp.exact, sp.timings = words, true, "scribe"
				sp.extraUSD = scribeCostUSD(mp3Seconds(audio))
				return sp, nil
			}
			v.logger.Warn("scribe timings failed; the captions use estimated timings", zap.Error(err))
		}
		return sp, nil
	}
	return spoken{}, fmt.Errorf("media: no builder for route %s", rt.Key)
}

// seedVoiceName labels a Seed Audio read by the voice it was asked to sound like.
func seedVoiceName(voice LibraryVoice) string {
	return "Seed Audio " + seedGender(voice)
}

func seedGender(voice LibraryVoice) string {
	if g := strings.ToLower(voice.Gender); g == "male" || g == "female" {
		return g
	}
	if g := premadeGender[voice.Name]; g != "" {
		return g
	}
	return "female"
}

// seedAccents are the accents a Seed Audio prompt names as they are; any other voice (the Kenyan
// defaults among them) is asked for a Kenyan accent, the accent of the ads' audience.
var seedAccents = map[string]string{"british": "British", "american": "American", "nigerian": "Nigerian"}

// seedVoicePrompt describes the speaker for Seed Audio 1.5 and quotes the lines without direction
// tags (it would read them aloud); the delivery's direction becomes the tone. My trial
// (2026-12-05) followed "says in Swahili" and a requested Kenyan accent, and kept the lines word for
// word. A tenant's brand_say adds how the business name is said, when the lines name it.
func seedVoicePrompt(voice LibraryVoice, d Delivery, req VoiceRequest) string {
	language, text := req.Language, strings.TrimSpace(stripTags(req.Text))
	accent := "Kenyan"
	if a, ok := seedAccents[strings.ToLower(voice.Accent)]; ok && language != "sw" {
		accent = a
	}
	lang := "English"
	if language == "sw" {
		lang = "Swahili"
	}
	tone := "warm, confident"
	if t := strings.TrimSpace(strings.Trim(strings.TrimSpace(d.Direction), "[]")); t != "" {
		tone = t
	}
	say := ""
	brand, hint := strings.TrimSpace(req.Brand), strings.TrimSpace(req.BrandSay)
	if brand != "" && hint != "" && !strings.EqualFold(brand, hint) && strings.Contains(strings.ToLower(text), strings.ToLower(brand)) {
		say = fmt.Sprintf(", saying the name %q as %q", brand, hint)
	}
	return fmt.Sprintf("A %s radio voice-over artist with a %s accent reads this ad in %s, with a %s tone, clearly and at a natural ad pace%s, "+
		"with no music and no sound effects: %q", seedGender(voice), accent, lang, tone, say, text)
}

// scribe times a stored voice-over with fal's ElevenLabs Scribe v2 speech to text.
func (v *Voices) scribe(ctx context.Context, key, audioURL string) ([]WordTiming, error) {
	var out struct {
		Words []struct {
			Text  string   `json:"text"`
			Start *float64 `json:"start"`
			End   *float64 `json:"end"`
			Type  string   `json:"type"`
		} `json:"words"`
	}
	input := map[string]any{"audio_url": audioURL, "diarize": false, "tag_audio_events": false}
	if err := v.queue.run(ctx, falJob(key, scribeEndpoint), input, &out); err != nil {
		return nil, err
	}
	var words []WordTiming
	for _, w := range out.Words {
		if (w.Type != "" && w.Type != "word") || w.Start == nil || w.End == nil || strings.TrimSpace(w.Text) == "" {
			continue
		}
		words = append(words, WordTiming{Text: strings.TrimSpace(w.Text), Start: *w.Start, End: *w.End})
	}
	if !ordered(words) {
		return nil, fmt.Errorf("scribe: no usable word timings")
	}
	return words, nil
}

// falTimings reads the timings fal's ElevenLabs v4 returns with timestamps on. fal's schema leaves
// the items untyped, so both shapes ElevenLabs uses are read: words ({text, start, end}) and
// characters (single-character items, or an alignment object with character arrays), grouped into
// words with direction tags left out. Anything else gives nil, and the timings are estimated.
func falTimings(raw json.RawMessage) []WordTiming {
	if len(raw) == 0 || string(raw) == "null" {
		return nil
	}
	type alignment struct {
		Chars  []string  `json:"characters"`
		Starts []float64 `json:"character_start_times_seconds"`
		Ends   []float64 `json:"character_end_times_seconds"`
	}
	fromAlignment := func(a alignment) []WordTiming {
		if len(a.Chars) == 0 || len(a.Starts) != len(a.Chars) || len(a.Ends) != len(a.Chars) {
			return nil
		}
		return wordsFromChars(a.Chars, a.Starts, a.Ends)
	}
	var obj alignment
	if json.Unmarshal(raw, &obj) == nil && len(obj.Chars) > 0 {
		return orderedOrNil(fromAlignment(obj))
	}
	var items []struct {
		Text      string   `json:"text"`
		Word      string   `json:"word"`
		Char      string   `json:"character"`
		Start     *float64 `json:"start"`
		End       *float64 `json:"end"`
		StartTime *float64 `json:"start_time"`
		EndTime   *float64 `json:"end_time"`
		alignment
	}
	if json.Unmarshal(raw, &items) != nil || len(items) == 0 {
		return nil
	}
	if len(items) == 1 && len(items[0].Chars) > 0 {
		return orderedOrNil(fromAlignment(items[0].alignment))
	}
	var chars []string
	var starts, ends []float64
	singleChars := true
	type timed struct {
		text       string
		start, end float64
	}
	var all []timed
	for _, it := range items {
		text := firstNonEmptyModel(it.Text, it.Word, it.Char)
		if text == "" {
			// A space between words, under any of the three names, kept for the character grouping.
			for _, raw := range []string{it.Text, it.Word, it.Char} {
				if raw != "" && strings.TrimSpace(raw) == "" {
					text = raw
					break
				}
			}
		}
		s, e := it.Start, it.End
		if s == nil {
			s = it.StartTime
		}
		if e == nil {
			e = it.EndTime
		}
		if s == nil || e == nil || text == "" {
			return nil
		}
		if utf8.RuneCountInString(text) != 1 {
			singleChars = false
		}
		all = append(all, timed{text, *s, *e})
	}
	if singleChars {
		for _, t := range all {
			chars, starts, ends = append(chars, t.text), append(starts, t.start), append(ends, t.end)
		}
		return orderedOrNil(wordsFromChars(chars, starts, ends))
	}
	var words []WordTiming
	for _, t := range all {
		w := strings.TrimSpace(t.text)
		if w == "" || (strings.HasPrefix(w, "[") && strings.HasSuffix(w, "]")) {
			continue
		}
		words = append(words, WordTiming{Text: w, Start: t.start, End: t.end})
	}
	return orderedOrNil(words)
}

func orderedOrNil(words []WordTiming) []WordTiming {
	if !ordered(words) {
		return nil
	}
	return words
}

// ordered reports usable timings: at least one word, none negative, none ending before it
// starts and none starting before the previous one.
func ordered(words []WordTiming) bool {
	if len(words) == 0 {
		return false
	}
	prev := 0.0
	for _, w := range words {
		if w.Start < 0 || w.End < w.Start || w.Start < prev-1e-6 {
			return false
		}
		prev = w.Start
	}
	return true
}

// choice is a request's voice choice.
func (v *Voices) choice(req VoiceRequest) VoiceChoice {
	defaults := v.defaults
	if list := v.speakerDefaults[strings.ToLower(req.Prefs.Gender)]; len(list) > 0 {
		defaults = list
	}
	return VoiceChoice{Name: req.Voice, Delivery: v.Delivery(req.Delivery), Prefs: req.Prefs, Defaults: defaults}
}

// directed opens the text with the delivery's direction tag, unless the text
// already starts with a tag of its own (the script's, or the owner's).
func directed(d Delivery, text string) string {
	if d.Direction == "" || strings.HasPrefix(strings.TrimSpace(text), "[") {
		return text
	}
	return d.Direction + " " + text
}

// eleven calls ElevenLabs text to speech with timestamps: the audio and the
// time of every character, grouped here into words. The delivery sets the
// voice settings and the opening direction tag.
func (v *Voices) eleven(ctx context.Context, key, model, voiceID string, req VoiceRequest) ([]byte, []WordTiming, error) {
	d := v.Delivery(req.Delivery)
	body, _ := json.Marshal(map[string]any{"text": directed(d, req.Text), "model_id": model, "language_code": req.Language,
		"voice_settings": d.Settings})
	endpoint := elevenBase + "/v1/text-to-speech/" + url.PathEscape(voiceID) + "/with-timestamps?output_format=mp3_44100_128"
	hr, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, nil, err
	}
	hr.Header.Set("xi-api-key", key)
	hr.Header.Set("Content-Type", "application/json")
	resp, err := v.http.Do(hr)
	if err != nil {
		return nil, nil, err
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
	if resp.StatusCode != http.StatusOK {
		return nil, nil, &errJobFailed{provider: "elevenlabs", status: fmt.Sprint(resp.StatusCode), detail: truncate(string(data), 300)}
	}
	var out struct {
		Audio     string `json:"audio_base64"`
		Alignment struct {
			Chars  []string  `json:"characters"`
			Starts []float64 `json:"character_start_times_seconds"`
			Ends   []float64 `json:"character_end_times_seconds"`
		} `json:"alignment"`
	}
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, nil, fmt.Errorf("elevenlabs: unreadable reply: %w", err)
	}
	audio, err := base64.StdEncoding.DecodeString(out.Audio)
	if err != nil || len(audio) == 0 {
		return nil, nil, fmt.Errorf("elevenlabs: no audio in the reply")
	}
	a := out.Alignment
	if len(a.Chars) == 0 || len(a.Starts) != len(a.Chars) || len(a.Ends) != len(a.Chars) {
		return nil, nil, fmt.Errorf("elevenlabs: no timings in the reply")
	}
	return audio, wordsFromChars(a.Chars, a.Starts, a.Ends), nil
}

// wordsFromChars groups character timings into words (runs without spaces).
// Bracketed directions ([excited], [Warm, upbeat tone]) are not spoken, so
// they are skipped: captions and scene timing see only the spoken words.
func wordsFromChars(chars []string, starts, ends []float64) []WordTiming {
	var words []WordTiming
	var cur strings.Builder
	start, end := 0.0, 0.0
	depth := 0
	flush := func() {
		if cur.Len() > 0 {
			words = append(words, WordTiming{Text: cur.String(), Start: start, End: end})
			cur.Reset()
		}
	}
	for i, c := range chars {
		switch {
		case c == "[":
			flush()
			depth++
			continue
		case c == "]" && depth > 0:
			depth--
			continue
		case depth > 0:
			continue
		}
		if strings.TrimSpace(c) == "" {
			flush()
			continue
		}
		if cur.Len() == 0 {
			start = starts[i]
		}
		cur.WriteString(c)
		end = ends[i]
	}
	flush()
	return words
}

// estimateWords spreads seconds over the words by their length, for a route
// that returns no timings. Captions then drift a little within each line.
func estimateWords(text string, seconds float64) []WordTiming {
	fields := strings.Fields(text)
	total := 0
	for _, f := range fields {
		total += utf8.RuneCountInString(f) + 1
	}
	if total == 0 || seconds <= 0 {
		return nil
	}
	words := make([]WordTiming, 0, len(fields))
	t := 0.0
	for _, f := range fields {
		d := seconds * float64(utf8.RuneCountInString(f)+1) / float64(total)
		words = append(words, WordTiming{Text: f, Start: t, End: t + d})
		t += d
	}
	return words
}

// mp3Seconds estimates an MP3's length from its size. fal's ElevenLabs route
// returns 128 kbit/s MP3; the assembler measures the exact length with ffmpeg.
func mp3Seconds(audio []byte) float64 {
	return float64(len(audio)) * 8 / 128000
}

// fetchAudio downloads a provider's audio output (voice, sound cue or music), up to 32 MB.
func fetchAudio(ctx context.Context, client *http.Client, url, what string) ([]byte, error) {
	data, _, err := fetchBytes(ctx, client, url, what, maxAudioBytes)
	return data, err
}

// fetchBytes downloads a file of at most limit bytes and returns it with its content type. A
// larger file is an error, never a cut-off copy.
func fetchBytes(ctx context.Context, client *http.Client, url, what string, limit int64) ([]byte, string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, "", err
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, "", fmt.Errorf("download %s: %w", what, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, "", fmt.Errorf("download %s: status %d", what, resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil || len(data) == 0 {
		return nil, "", fmt.Errorf("download %s: %v", what, err)
	}
	if int64(len(data)) > limit {
		return nil, "", fmt.Errorf("download %s: larger than %d MB", what, limit>>20)
	}
	return data, resp.Header.Get("Content-Type"), nil
}
