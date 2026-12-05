package media

import (
	"image/color"
	"strings"
)

// posterScenePrompt is the scene prompt for one poster. Two lessons from the owner's reference
// posters (decisions log 164, 2026-12-03):
//   - the brand's colours are carried into the props and set, so the picture already looks like the
//     brand before any words are drawn (Recraft also gets them as colours; the other routes only read
//     words);
//   - when the owner's product photo is used the pack stays exactly as it is, label and logo
//     included: "no logos" alone made edit models blur or redraw the product's own brand.
func posterScenePrompt(req PosterRequest) string {
	p := strings.TrimRight(strings.TrimSpace(req.Prompt), ". ")
	var b strings.Builder
	b.WriteString(p)
	b.WriteString(". Advertising photo")
	if names := paletteNames(req.Palette); names != "" {
		b.WriteString(", colour scheme in the brand's ")
		b.WriteString(names)
		b.WriteString(" carried into the props, clothing and set, natural and not overdone")
	}
	b.WriteString(".")
	layout := CleanLayout(req.Overlay.Layout)
	// The business's town, as a video's setting brief places every scene (owner, 2026-12-04).
	place := strings.TrimRight(strings.TrimSpace(req.Place), ". ")
	if a := strings.TrimRight(strings.TrimSpace(req.Audience), ". "); a != "" && layout != LayoutHero {
		// The reference posters show the people the offering is for.
		b.WriteString(" Show the people it is for: ")
		b.WriteString(truncate(a, 160))
		if place != "" {
			b.WriteString(", in a real everyday setting in ")
			b.WriteString(truncate(place, 120))
		}
		b.WriteString(".")
	} else if place != "" && layout != LayoutHero {
		b.WriteString(" Set in a real everyday place in ")
		b.WriteString(truncate(place, 120))
		b.WriteString(".")
	}
	if p := peopleLine(req.People); p != "" && layout != LayoutHero {
		b.WriteString(" ")
		b.WriteString(p)
		b.WriteString(".")
	}
	if layout == LayoutHero {
		b.WriteString(" The product is the hero: a clean, styled pack shot or flat lay with simple props.")
	}
	b.WriteString(posterLook)
	if layout == LayoutCombo {
		b.WriteString(" The products are shown together as one set, side by side in the upper half.")
	}
	if len(req.PhotoURLs) > 0 {
		b.WriteString(" Keep the product from the photo exactly as it is: same shape, colours, label and logo, sharp and readable; do not redraw or translate its label.")
		b.WriteString(" Add no other text, letters, words, logos or watermark.")
	} else {
		b.WriteString(" No text, no letters, no words, no logos, no watermark.")
	}
	if (rowsLayout(layout) || layout == LayoutCombo) && len(req.Overlay.Points) > 0 || layout == LayoutKeywordDM {
		// The rows, the combo's products and the keyword note need more room than a headline.
		b.WriteString(" Keep the lower half calm and uncluttered for a text overlay.")
	} else {
		b.WriteString(" Keep the lower third calm and uncluttered for a text overlay.")
	}
	return b.String()
}

// paletteNames names up to three distinct brand colours in words ("purple and yellow").
func paletteNames(p [][3]int) string {
	var names []string
	seen := map[string]bool{}
	for _, c := range p {
		n := colourName(color.RGBA{uint8(clamp(c[0])), uint8(clamp(c[1])), uint8(clamp(c[2])), 0xff})
		if seen[n] {
			continue
		}
		seen[n] = true
		names = append(names, n)
		if len(names) == 3 {
			break
		}
	}
	switch len(names) {
	case 0:
		return ""
	case 1:
		return names[0]
	}
	return strings.Join(names[:len(names)-1], ", ") + " and " + names[len(names)-1]
}

// Who is who a generated picture or clip shows: the people the offering is for (Audience) and
// the people of the brand's market (People, "Black Kenyan people"). marketflow-api resolves
// People from the tenant's country and its creative.cast_look settings (owner, 2026-12-05: a
// Kenyan brand's storyboard came back with white people because no prompt named the market).
type Who struct {
	Audience string
	People   string
}

// peopleLine is the casting line every people prompt carries; "" when People is unknown.
func peopleLine(people string) string {
	people = strings.TrimRight(strings.TrimSpace(people), ". ")
	if people == "" {
		return ""
	}
	return "Everyone in view is " + truncate(people, 120) + ", as in the brand's own market; never people of another background by default"
}

// withStillCues adds the brand colours, the people the offering is for and the market's people
// to a generated storyboard still's scene, as the poster scene and the clip prompts do (decisions
// log 177). The storyboard and the render's plan both use it, so a still's prompt stays the same.
func withStillCues(visual string, palette [][3]int, who Who) string {
	names := paletteNames(palette)
	audience := strings.TrimRight(strings.TrimSpace(who.Audience), ". ")
	people := peopleLine(who.People)
	if names == "" && audience == "" && people == "" {
		return visual
	}
	v := strings.TrimRight(strings.TrimSpace(visual), ". ")
	if names != "" {
		v += ". The brand's " + names + " carried into the props, clothing and set, natural and not overdone"
	}
	if audience != "" {
		v += ". Any people shown are the ones it is for: " + truncate(audience, 160)
	}
	if people != "" {
		v += ". " + people
	}
	return v
}

// posterExpect is what the self-review is told the poster shows. With the owner's product photo,
// the pack's own label and maker's logo belong in the picture: they are not another company's
// brand or invented writing.
func posterExpect(req PosterRequest) string {
	if len(req.PhotoURLs) == 0 {
		return req.Prompt
	}
	return strings.TrimRight(strings.TrimSpace(req.Prompt), ". ") +
		". The product's own pack, with its real printed label and maker's logo, is meant to be in the picture (not wrong_brand, not text_artefact)."
}
