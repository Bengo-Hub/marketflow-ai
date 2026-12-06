package media

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/url"
	"slices"
	"strings"
)

// A scene's voice and its picture are cached under two keys (owner, 2026-12-05: hadia's v3 remade
// all six scenes for USD 3.11 when one scene changed, because one hash covered a scene's voice and
// picture together and the revision named the voice the first render had picked). A wording or
// voice setting change remakes only the voices; a new visual remakes only that scene's clip. A
// presenter's lip-sync is made from its voice, so its picture key holds the voice key too.
//
// What stays out of both keys on purpose: the scene rule lines (ScriptScene.Extra), the review
// settings, the music, the sound cue and the audio level (all mixed in at assembly or used only to
// steer prompts), the end card and the other scenes. The scene's scripted length stays out of the
// picture key too: a music-only ad gives silent scenes a length from their captions, and switching
// between music only and music and voice must never remake a clip (a longer scene holds the clip's
// last frame, as it always has).

// voiceKey names everything that shapes a scene's voice-over; "" for a scene with no words.
func voiceKey(req AdRequest, s ScriptScene, deliveryPrint, speaker, voice string) string {
	words := strings.TrimSpace(s.Voiceover)
	if words == "" {
		return ""
	}
	parts := map[string]any{"v": 2, "voiceover": words, "voice": voice, "delivery": req.Delivery,
		"language": req.Language, "gender": req.Prefs.Gender, "accent": req.Prefs.Accent, "seed": req.Seed,
		"voice_tier": tierOf(req)}
	if deliveryPrint != "" {
		parts["delivery_settings"] = deliveryPrint
	}
	if speaker != "" {
		parts["speaker"] = speaker
	}
	return keyOf(parts)
}

// visualKey names everything that shapes a paid scene's picture (a clip or a lip-synced presenter);
// "" for a scene that makes no picture (a photo or the owner's footage is shown as it is).
func visualKey(req AdRequest, s ScriptScene, sp ScenePlan, voice string) string {
	if sp.Work != WorkPresenter && sp.Work != WorkClip {
		return ""
	}
	parts := map[string]any{"v": 2, "kind": kindOf(req.Kind), "tier": sceneTier(req, sp), "route_class": routeClass(sp),
		"shot": s.Shot, "work": sp.Work, "source": stableLink(sp.source), "visual": strings.TrimSpace(s.Visual),
		"format": req.Format}
	if set := strings.TrimSpace(s.Setting); set != "" {
		parts["setting"] = set
	}
	if m := strings.TrimSpace(s.Move); m != "" && sp.Work == WorkClip {
		parts["move"] = m
	}
	if sp.Work == WorkPresenter {
		parts["seed"], parts["voice_key"] = req.Seed, voice
	}
	return keyOf(parts)
}

// routeClass is the kind of route a clip needs: one that keeps writing clean or any.
func routeClass(sp ScenePlan) string {
	if sp.AvoidText {
		return "text_safe"
	}
	return "any"
}

func keyOf(parts map[string]any) string {
	b, _ := json.Marshal(parts) // map keys are sorted, so the key is stable
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

// signedParams are the query parameters of a signed link: they change on every call while the
// picture stays the same.
var signedParams = []string{"x-amz-", "signature", "expires", "key-pair-id", "awsaccesskeyid", "x-goog-", "token", "sig", "se", "sp", "sv", "sr"}

// stableLink is a picture's link without its signature, so the same picture keeps the same key, but
// with the rest of its query: a site's image proxy (/_next/image?url=...) serves a different picture
// for each query, and stableSource, which drops the whole query, gave every such picture one key.
func stableLink(src string) string {
	u, err := url.Parse(src)
	if err != nil || u.RawQuery == "" {
		return stableSource(src)
	}
	q := u.Query()
	for k := range q {
		lk := strings.ToLower(k)
		for _, p := range signedParams {
			if lk == p || (strings.HasSuffix(p, "-") && strings.HasPrefix(lk, p)) {
				q.Del(k)
				break
			}
		}
	}
	u.RawQuery = q.Encode()
	return u.String()
}

// sameVoice reports whether a cached scene was read by the voice this request names.
func sameVoice(named, used string) bool {
	named, used = strings.TrimSpace(named), strings.TrimSpace(used)
	return named != "" && used != "" && strings.EqualFold(named, used)
}

// sceneMatch is where a scene's voice and picture come from in the cache.
type sceneMatch struct {
	voice, visual *SceneCache
	voiceKey      string // the key the voice is kept under (the matched one when reused)
}

// cue is the cached entry whose sound cue the scene may keep: the picture's, else the voice's.
func (m sceneMatch) cue() SceneCache {
	for _, c := range []*SceneCache{m.visual, m.voice} {
		if c != nil && c.SFXKey != "" {
			return *c
		}
	}
	return SceneCache{}
}

// matchScene looks a scene's voice and picture up in the cache, each on its own. A cache entry
// written before the keys were split (it has only Hash) still matches the whole scene when its
// old hash is the one this request gives, including the case of a revision that names the voice
// the earlier render picked (the old entry was hashed with no voice named).
func (a *Ads) matchScene(ctx context.Context, req AdRequest, s ScriptScene, sp ScenePlan, deliveryPrint, speaker string) sceneMatch {
	m := sceneMatch{voiceKey: voiceKey(req, s, deliveryPrint, speaker, req.Voice)}
	if len(req.Cache) == 0 || a.files == nil {
		return m
	}
	needVoice, needVisual := sp.Chars > 0, sp.Work == WorkPresenter || sp.Work == WorkClip
	alt := "" // the voice key with no voice named, for a revision naming the voice its parent used
	if req.Voice != "" && m.voiceKey != "" {
		alt = voiceKey(req, s, deliveryPrint, speaker, "")
	}
	legacy := sceneHashFor(req, s, sp, deliveryPrint, speaker)
	legacyAlt := ""
	if req.Voice != "" {
		r := req
		r.Voice = ""
		legacyAlt = sceneHashFor(r, s, sp, deliveryPrint, speaker)
	}
	keys := make([]string, 0, len(req.Cache))
	for k := range req.Cache {
		keys = append(keys, k)
	}
	slices.Sort(keys) // the same request always picks the same entries
	voiceOK := func(c SceneCache) bool { return c.AudioKey != "" && a.files.Exists(ctx, c.AudioKey) }
	visualOK := func(c SceneCache) bool { return c.VideoKey != "" && a.files.Exists(ctx, c.VideoKey) }
	// The old single hash: the whole scene or nothing.
	for _, k := range keys {
		c := req.Cache[k]
		if c.VoiceHash != "" || c.VisualHash != "" || c.Hash == "" {
			continue
		}
		if c.Hash != legacy && (legacyAlt == "" || c.Hash != legacyAlt || !sameVoice(req.Voice, c.Voice)) {
			continue
		}
		if (needVoice && !voiceOK(c)) || (needVisual && !visualOK(c)) {
			continue
		}
		cc := c
		if needVoice {
			m.voice = &cc
		}
		if needVisual {
			m.visual = &cc
		}
		if !needVoice && !needVisual {
			m.voice = &cc // nothing to make: the scene is kept as it was
		}
		return m
	}
	if needVoice {
		for _, k := range keys {
			c := req.Cache[k]
			if c.VoiceHash == "" || !voiceOK(c) {
				continue
			}
			if c.VoiceHash == m.voiceKey || (alt != "" && c.VoiceHash == alt && sameVoice(req.Voice, c.Voice)) {
				cc := c
				m.voice, m.voiceKey = &cc, c.VoiceHash
				break
			}
		}
	}
	if needVisual {
		want := visualKey(req, s, sp, m.voiceKey)
		for _, k := range keys {
			c := req.Cache[k]
			if c.VisualHash == want && visualOK(c) {
				cc := c
				m.visual = &cc
				break
			}
		}
	}
	return m
}
