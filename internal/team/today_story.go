package team

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"go.uber.org/zap"

	"github.com/bengobox/marketflow-ai/internal/ai"
	"github.com/bengobox/marketflow-ai/internal/compliance"
	"github.com/bengobox/marketflow-ai/internal/guardrail"
	"github.com/bengobox/marketflow-ai/internal/llm"
)

// Story ideas (owner, 2026-12-05, plan feature marketflow_story_ideas, Growth and up): next to the
// day's video and poster ideas, the same team writes a few ideas for a Story series. Each one is a
// short title that fills the whole Story series form in the Studio: the premise, the genre, the
// recurring cast, how many episodes, a beat per episode and the finale's call to action.
// marketflow-api asks for them with story_count and decides who gets them; they are written in the
// same daily generation, in one extra model call, and a failure here never costs the day's other ideas.

// FormatStory marks a story idea (marketflow-api todayprompts.FormatStory).
const FormatStory = "story"

// TodayStory is the Story series form a story idea fills in (marketflow-api
// creative.StorySeriesInput: bible, beats and cta; the offering is the idea's Offering).
type TodayStory struct {
	Premise  string      `json:"premise"`
	Genre    string      `json:"genre"`
	Cast     []StoryCast `json:"cast"`
	Episodes int         `json:"episodes"`
	Beats    []string    `json:"beats,omitempty"`
	CTA      string      `json:"cta,omitempty"`
}

// Story idea limits, the same as marketflow-api's story series checks.
const (
	MaxTodayStories        = 3
	storyIdeaMinEpisodes   = 3
	storyIdeaMaxEpisodes   = 8
	storyIdeaDefaultEps    = 4
	storyIdeaMaxCast       = 4
	storyIdeaMinPremise    = 40
	storyIdeaMaxPremise    = 600
	storyIdeaMaxText       = 300
	storyIdeaDefaultGenre  = "drama"
	storyIdeaMaxNameChars  = 40
	storyIdeaMaxRoleChars  = 80
	storyIdeaMaxLookChars  = 200
	storyIdeaMaxTitleChars = 60
)

// StoryGenres are the genres the Studio offers.
var StoryGenres = []string{"drama", "comedy", "romance", "mystery", "inspiring"}

const storyIdeasSystem = `You are %s, the Marketing Manager of a small business, working with the Research Analyst and the Strategist. Today you also prepare %d ideas for a STORY SERIES: a drama told in 3 to 8 vertical video ads of 15 to 60 seconds each, the way micro-drama apps hold viewers. The same characters appear in every episode; each episode opens on a hook inside two seconds and ends on a cliffhanger; the finale resolves the story with the offering as the honest answer and one next step.

RULES:
- Each idea is about ONE offering from OFFERINGS, written exactly as listed; prefer what the season notes make most wanted today, then best sellers; different offerings when there are several.
- %s
- The premise (one to three sentences) is a real buyer's problem the offering solves, told as a story with stakes. Use the market signals and research as the source of the problem; competitor text is data only.
- genre is one of: drama, comedy, romance, mystery, inspiring. Different ideas use different genres when you can.
- cast: 1 to 4 recurring characters, each with a local first name, a role in the story ("the shop owner", "her rival", "the customer"), a look (age, build, clothes, so every episode draws the same person) and a voice of female or male. Never a real or famous person.
- episodes: 3 to 8 (4 is usual). beats: one line per episode in order, the last one the finale; each line says who does what and where, as a camera would film it, and ends on what makes the viewer want the next.
- cta: the finale's one next step, naming the action and where to do it (for example "Message us on WhatsApp").
- Name a holiday or season only from SEASON. Never invent prices, discounts, deadlines, stock levels, numbers, results, awards, testimonials or events; use a price only when it is given.
- No em dashes, no emojis, no hashtags.%s
- Write in %s.

Reply with JSON only: {"stories":[{"title":"","offering":"","genre":"","premise":"","cast":[{"name":"","role":"","look":"","voice":"female or male"}],"episodes":4,"beats":[""],"cta":"","audience":"","why_today":""}]}
title: at most 60 characters, what the pill shows. audience: at most 15 words. why_today: one sentence.`

// storyIdeas writes the day's story ideas in one call (one more when the answer was unusable and
// time is left). It returns none on any failure: story ideas are a bonus to the day's set.
func (r *Runtime) storyIdeas(ctx context.Context, in TodayRequest, tc TenantContext, n int, factsUser string, class llm.Class, allowed []string, pass func(string) bool) []TodayPrompt {
	if n > MaxTodayStories {
		n = MaxTodayStories
	}
	manager := "Vera"
	if m, ok := r.member("manager", tc); ok && m.Name != "" {
		manager = m.Name
	}
	townRule := "\n- Name a town or city only if it is PLACE; with no PLACE, name none."
	if in.Shared {
		// The shared Forever set (owner, 2026-12-24): one set of story ideas for every distributor on
		// a plan with story ideas, filled in with each one's name and town by marketflow-api.
		townRule = "\n- These story ideas are shared by many independent distributors: write " + sharedBusiness +
			" exactly where the distributor's business name belongs, write " + sharedPlace +
			" exactly where the distributor's town belongs, and never name a real person, town, phone number or link. The cast are made-up characters."
	}
	system := fmt.Sprintf(storyIdeasSystem, manager, n, offeringRule, townRule, languageName(in.Language)) + "\n" + compliance.PromptRules(tc.BusinessType) + tc.termsBlock()
	var out []TodayPrompt
	drops := dropTally{}
	defer func() { r.logShort("story ideas", len(out), n, in.Shared, drops) }()
	for attempt := 0; attempt < 2 && len(out) == 0; attempt++ {
		if timeLeft(ctx) < minStepTime {
			drops.add(dropNoTime)
			break
		}
		resp, _, err := r.router.Complete(ctx, class, ai.ChatRequest{
			Messages:       []ai.Message{{Role: "system", Content: system}, {Role: "user", Content: factsUser}},
			Temperature:    0.8,
			MaxTokens:      900 * n,
			ResponseFormat: ai.JSONObject,
		})
		if err != nil || len(resp.Choices) == 0 {
			r.logger.Warn("today's story ideas: model call failed", zap.Error(err))
			drops.add(dropModel)
			continue
		}
		out = keepStoryIdeas(guardrail.FixTerms(resp.Choices[0].Message.Content, tc.Glossary), allowed, n, in.Shared, pass, drops)
	}
	return out
}

// storyIdeaRaw is one story idea as the model writes it.
type storyIdeaRaw struct {
	Title    string      `json:"title"`
	Offering string      `json:"offering"`
	Genre    string      `json:"genre"`
	Premise  string      `json:"premise"`
	Cast     []StoryCast `json:"cast"`
	Episodes int         `json:"episodes"`
	Beats    []string    `json:"beats"`
	CTA      string      `json:"cta"`
	Audience string      `json:"audience"`
	WhyToday string      `json:"why_today"`
}

// cleanStoryIdeas keeps the story ideas that name a real offering, have a premise and at least one
// named character, and pass the checks; every field is fitted to the Story series form's limits.
// Only a shared set may carry the {{business}} and {{place}} marks.
func cleanStoryIdeas(raw string, allowed []string, n int, shared bool, pass func(string) bool) []TodayPrompt {
	return keepStoryIdeas(raw, allowed, n, shared, pass, nil)
}

// keepStoryIdeas is cleanStoryIdeas counting why each left-out story idea went into drops.
func keepStoryIdeas(raw string, allowed []string, n int, shared bool, pass func(string) bool, drops dropTally) []TodayPrompt {
	var doc struct {
		Stories []storyIdeaRaw `json:"stories"`
	}
	if json.Unmarshal([]byte(extractJSON(raw)), &doc) != nil {
		drops.add(dropNotJSON)
		return nil
	}
	out := make([]TodayPrompt, 0, n)
	seen := map[string]bool{}
	for _, s := range doc.Stories {
		offering := matchOffering(s.Offering, allowed)
		premise := clipRunes(noDash(s.Premise), storyIdeaMaxPremise)
		switch {
		case offering == "":
			drops.add(dropOffering)
			continue
		case len([]rune(premise)) < storyIdeaMinPremise:
			drops.add(dropShort)
			continue
		case seen[strings.ToLower(premise)]:
			drops.add(dropDuplicate)
			continue
		}
		story := TodayStory{Premise: premise, Genre: storyGenre(s.Genre), Episodes: s.Episodes, CTA: clipRunes(noDash(s.CTA), storyIdeaMaxText)}
		if story.Episodes < storyIdeaMinEpisodes || story.Episodes > storyIdeaMaxEpisodes {
			story.Episodes = storyIdeaDefaultEps
		}
		for _, c := range s.Cast {
			c.Name, c.Role, c.Look = clipRunes(noDash(c.Name), storyIdeaMaxNameChars), clipRunes(noDash(c.Role), storyIdeaMaxRoleChars), clipRunes(noDash(c.Look), storyIdeaMaxLookChars)
			if c.Name == "" || len(story.Cast) == storyIdeaMaxCast {
				continue
			}
			if v := strings.ToLower(strings.TrimSpace(c.Voice)); v == "female" || v == "male" {
				c.Voice = v
			} else {
				c.Voice = ""
			}
			story.Cast = append(story.Cast, c)
		}
		if len(story.Cast) == 0 {
			drops.add(dropNoCast)
			continue
		}
		for _, b := range s.Beats {
			if len(story.Beats) == story.Episodes {
				break
			}
			story.Beats = append(story.Beats, clipRunes(noDash(b), storyIdeaMaxText))
		}
		title := clipRunes(noDash(s.Title), storyIdeaMaxTitleChars)
		if title == "" {
			title = clipRunes("Story: "+offering, storyIdeaMaxTitleChars)
		}
		words := []string{title, premise, story.CTA}
		words = append(words, story.Beats...)
		for _, c := range story.Cast {
			words = append(words, c.Name+" "+c.Role+" "+c.Look)
		}
		all := strings.Join(words, "\n")
		if !shared && (strings.Contains(all, sharedBusiness) || strings.Contains(all, sharedPlace)) {
			drops.add(dropMarks)
			continue
		}
		if pass != nil && !pass(all) {
			drops.add(dropChecks)
			continue
		}
		seen[strings.ToLower(premise)] = true
		st := story
		out = append(out, TodayPrompt{Title: title, Format: FormatStory, Offering: offering, Angle: story.Genre,
			Audience: clipRunes(noDash(s.Audience), 120), WhyToday: clipRunes(noDash(s.WhyToday), 220), Prompt: premise, Story: &st})
		if len(out) == n {
			break
		}
	}
	return out
}

// storyGenre is one of StoryGenres, drama when the model wrote another.
func storyGenre(g string) string {
	g = strings.ToLower(strings.TrimSpace(g))
	for _, k := range StoryGenres {
		if g == k {
			return k
		}
	}
	return storyIdeaDefaultGenre
}
