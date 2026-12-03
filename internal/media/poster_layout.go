package media

import (
	"image"
	"image/color"
	"regexp"
	"strconv"
	"strings"
	"unicode"

	"golang.org/x/image/font"
	"golang.org/x/image/font/opentype"
	"golang.org/x/image/math/fixed"
	"golang.org/x/image/vector"
)

// Poster layouts (decisions log 164, 2026-12-03, from the owner's 11 reference posters). The
// marketing team's poster brief names a layout; the words are still drawn here, never by the image
// model, so prices, names, dates and phones stay exact. Every layout keeps the band under the words
// and its measured 4.5:1 contrast (bandUnderWords), and coloured shapes behind white words are
// darkened until white on them passes 4.5:1 too (highlightFor).
//   - event: icon rows for the date, the place and the time
//   - list: numbered rows (the save-worthy "5 signs" kind)
//   - benefits: 3 to 5 rows, each with a check mark
//   - teaser: a centred minimal headline and one call to action on a pill
//   - hero: the product as the hero with the brand and a few words only
//   - combo: 2 to 3 products, each with a short callout, and a small "How to use" box (decisions
//     log 178). Points are the products ("Aloe Vera Gel - daily gut support"); a point that starts
//     with "Use:" or "How to use:" goes in the box.
//   - keyword_dm: a paper note saying "DM me the word" and the keyword (the accent word), for a
//     comment or DM keyword campaign (decisions log 178)
//
// "" keeps the band layout every poster had before.

// Layout names.
const (
	LayoutEvent     = "event"
	LayoutList      = "list"
	LayoutBenefits  = "benefits"
	LayoutTeaser    = "teaser"
	LayoutHero      = "hero"
	LayoutCombo     = "combo"
	LayoutKeywordDM = "keyword_dm"
)

// maxComboProducts and maxComboUse are how many products and "How to use" rows a combo draws.
const (
	maxComboProducts = 3
	maxComboUse      = 2
	// maxKeyword is the longest keyword the note draws.
	maxKeyword = 20
)

// dmLeads are the note's first line above the keyword, in the ad's language (decisions log 186).
// Kenyan promotions write "Tuma neno ... kwa ..." for a keyword to send, so Swahili asks to send
// this word by DM; the mix of English and Swahili uses the everyday "Ni-DM". The keyword itself is
// drawn as the owner wrote it.
var dmLeads = map[string]string{
	"en":  "DM me the word",
	"sw":  "Tuma neno hili kwa DM",
	"mix": "Ni-DM neno hili",
}

// dmLeadFor is the note's lead in lang; English for "" or a language without one.
func dmLeadFor(lang string) string {
	if l, ok := dmLeads[strings.ToLower(strings.TrimSpace(lang))]; ok {
		return l
	}
	return dmLeads["en"]
}

// Paper note colours: a warm cream paper with near-black words (far above 4.5:1).
var (
	noteFill  = color.RGBA{0xfb, 0xf3, 0xd9, 0xff}
	noteFold  = color.RGBA{0xe6, 0xda, 0xb8, 0xff}
	noteInk   = color.RGBA{0x22, 0x22, 0x22, 0xff}
	noteShade = color.RGBA{0, 0, 0, 0x55}
)

// maxPoints is how many rows a layout draws.
const maxPoints = 5

// maxFit is how many steps fitLayout may take to keep the words below the logo row: steps 1 to 3
// shrink the rows (step 3 also drops the subline); a combo then drops its How to use box (4) and
// keeps 2 products (5).
const maxFit = 6

// CleanLayout keeps a known layout ("product_hero" reads as hero); anything else is "".
func CleanLayout(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	switch s {
	case "product_hero":
		s = LayoutHero
	case "keyword dm", "keyword-dm", "keyworddm", "dm_keyword":
		s = LayoutKeywordDM
	}
	switch s {
	case LayoutEvent, LayoutList, LayoutBenefits, LayoutTeaser, LayoutHero, LayoutCombo, LayoutKeywordDM:
		return s
	}
	return ""
}

// useRe marks a combo point that belongs in the "How to use" box.
var useRe = regexp.MustCompile(`(?i)^\s*(how to use|use|directions)\s*[:\-–]\s*`)

// comboParts splits a combo's points into up to 3 products and up to 2 "How to use" rows.
func comboParts(points []string) (products, use []string) {
	for _, p := range points {
		if loc := useRe.FindStringIndex(p); loc != nil {
			if u := strings.TrimSpace(p[loc[1]:]); u != "" && len(use) < maxComboUse {
				use = append(use, u)
			}
			continue
		}
		if len(products) < maxComboProducts {
			products = append(products, p)
		}
	}
	return products, use
}

// splitCallout splits "Aloe Vera Gel - daily gut support" into the name and its callout.
func splitCallout(p string) (string, string) {
	for _, sep := range []string{" - ", " – ", " — ", ": "} {
		if i := strings.Index(p, sep); i > 0 {
			return strings.TrimSpace(p[:i]), strings.TrimSpace(p[i+len(sep):])
		}
	}
	return p, ""
}

// dmKeyword is the note's keyword: the accent word, one short word in capitals, or "".
func dmKeyword(o Overlay) string {
	k := strings.ToUpper(strings.Trim(strings.TrimSpace(o.AccentWord), `"'“”‘’`))
	if k == "" || len([]rune(k)) > maxKeyword || strings.ContainsAny(k, " \n\r\t") {
		return ""
	}
	return k
}

// rowsLayout reports whether a layout draws the rows.
func rowsLayout(l string) bool { return l == LayoutEvent || l == LayoutList || l == LayoutBenefits }

// cleanPoints keeps up to five non-empty rows with single spaces.
func cleanPoints(list []string) []string {
	var out []string
	for _, p := range list {
		if p = strings.Join(strings.Fields(p), " "); p != "" {
			out = append(out, p)
			if len(out) == maxPoints {
				break
			}
		}
	}
	return out
}

// fitLayout settles the layout and, when the words would climb into the logo's row at the top,
// draws the rows smaller and then leaves out the subline.
func fitLayout(W, H int, o Overlay) Overlay {
	o.Layout = CleanLayout(o.Layout)
	o.Points = cleanPoints(o.Points)
	if rowsLayout(o.Layout) && len(o.Points) == 0 {
		o.Layout = "" // a list with no rows is the band layout
	}
	if products, _ := comboParts(o.Points); o.Layout == LayoutCombo && len(products) == 0 {
		o.Layout = "" // a combo with no products is the band layout
	}
	if o.Layout == LayoutKeywordDM && dmKeyword(o) == "" {
		o.Layout = "" // no keyword, no note
	}
	if o.Layout == "" {
		return o
	}
	limit := layoutUnit(W, H)*6/100 + H/9
	for o.fit = 0; o.fit < maxFit; o.fit++ {
		if wordsTop(W, H, o) >= limit {
			break
		}
	}
	return o
}

// drawLayout lays the words out bottom-up for a named layout and returns the top.
func drawLayout(canvas *image.RGBA, bold, reg *opentype.Font, o Overlay) int {
	W, H := canvas.Bounds().Dx(), canvas.Bounds().Dy()
	U := layoutUnit(W, H)
	margin := U * 6 / 100
	textW := W - 2*margin
	y := H - margin
	gap := H * 2 / 100
	scale := 1 - 0.1*float64(min(o.fit, 3))
	cta, head := strings.TrimSpace(o.CTA), strings.TrimSpace(o.Headline)

	if o.Layout == LayoutTeaser {
		// Minimal: one call to action on a pill and the headline centred above it.
		if cta != "" {
			y = drawPill(canvas, bold, cta, margin, y, textW, U, o.Accent)
			y -= gap
		}
		if head != "" {
			y = drawHeadline(canvas, bold, head, margin, y, textW, float64(U)/11*scale, 3, o.AccentWord, o.Accent, true)
		}
		return y
	}

	if page := pageOf(o.Contacts); page != "" {
		y = drawPage(canvas, reg, page, margin, y, textW, U, o.Accent)
	}
	if list := CleanContacts(o.Contacts); len(list) > 0 {
		y = drawContacts(canvas, reg, list, margin, y, textW, U, o.Accent)
		y -= gap
	}
	if cta != "" {
		y = drawCTA(canvas, bold, cta, margin, y, textW, U, o.Accent)
		y -= gap
	}
	if o.Layout == LayoutHero {
		// The product carries the picture: the brand, a short headline and the way to buy.
		if head != "" {
			y = drawHeadline(canvas, bold, head, margin, y, textW, float64(U)/16, 2, o.AccentWord, o.Accent, false)
		}
		return y
	}
	if price := strings.TrimSpace(o.Price); price != "" {
		y = drawChip(canvas, bold, price, margin, y, U, o.Accent)
		y -= gap
	}
	switch o.Layout {
	case LayoutCombo:
		products, use := comboParts(o.Points)
		if o.fit >= 4 {
			use = nil // no room: the How to use box goes first
		}
		if o.fit >= 5 && len(products) > 2 {
			products = products[:2]
		}
		if len(use) > 0 {
			y = drawUseBox(canvas, bold, reg, use, margin, y, textW, float64(U)/28*scale, o.Accent)
			y -= gap
		}
		y = drawCallouts(canvas, bold, reg, products, margin, y, textW, float64(U)/24*scale, o.Accent)
	case LayoutKeywordDM:
		y = drawNote(canvas, bold, reg, dmLeadFor(o.Language), dmKeyword(o), margin, y, textW, U, scale, o.Accent)
	default:
		y = drawRows(canvas, reg, bold, o.Layout, o.Points, margin, y, textW, float64(U)/24*scale, o.Accent)
	}
	y -= gap
	if sub := strings.TrimSpace(o.Subline); sub != "" && o.fit < 3 {
		y = drawBlock(canvas, reg, sub, margin, y, textW, float64(U)/26*scale, 2, color.RGBA{0xee, 0xee, 0xee, 0xff})
		y -= H / 100
	}
	if head != "" {
		y = drawHeadline(canvas, bold, head, margin, y, textW, float64(U)/14*scale, 3, o.AccentWord, o.Accent, false)
	}
	return y
}

// drawRows draws the rows bottom-up, each with its marker (a number, a check, or the date, place
// or time icon), wrapped to two lines; it returns the top.
func drawRows(dst *image.RGBA, f, bold *opentype.Font, layout string, rows []string, x, bottom, width int, size float64, accent color.RGBA) int {
	icon := int(size * 1.3)
	gap := int(size * 0.55)
	between := int(size * 0.45)
	fill := highlightFor(accent)
	y := bottom
	for i := len(rows) - 1; i >= 0; i-- {
		lines, fc, sz := fitLines(f, rows[i], width-icon-gap, size, 2)
		lineH := int(sz * 1.18)
		h := max(icon, lineH*len(lines))
		top := y - h
		for j, l := range lines {
			drawLine(dst, fc, l, x+icon+gap, top+lineH*(j+1)-int(sz*0.22), sz, color.White)
		}
		mid := top + max(icon, lineH)/2 // level with the first line
		r := image.Rect(x, mid-icon/2, x+icon, mid-icon/2+icon)
		drawMarker(dst, bold, layout, i, rows[i], r, fill)
		y = top - between
	}
	return y + between
}

// drawMarker draws a row's marker in r: a numbered disc (list), a check (benefits), or the date,
// place or time icon (event), white on the darkened brand colour.
func drawMarker(dst *image.RGBA, bold *opentype.Font, layout string, i int, text string, r image.Rectangle, fill color.RGBA) {
	s := float32(r.Dx())
	cx, cy := float32(r.Min.X)+s/2, float32(r.Min.Y)+s/2
	fillPath(dst, func(z *vector.Rasterizer) { circle(z, cx, cy, s/2, false) }, fill)
	white := color.RGBA{0xff, 0xff, 0xff, 0xff}
	switch layout {
	case LayoutList:
		n := strconv.Itoa(i + 1)
		fc, err := face(bold, float64(s)*0.55)
		if err != nil {
			return
		}
		w := font.MeasureString(fc, n).Ceil()
		d := &font.Drawer{Dst: dst, Src: image.NewUniform(white), Face: fc,
			Dot: fixed.P(int(cx)-w/2, int(cy+s*0.2))}
		d.DrawString(n)
	case LayoutBenefits:
		t := s * 0.11
		fillPath(dst, func(z *vector.Rasterizer) { thickLine(z, cx-s*0.22, cy+s*0.02, cx-s*0.06, cy+s*0.18, t) }, white)
		fillPath(dst, func(z *vector.Rasterizer) { thickLine(z, cx-s*0.06, cy+s*0.18, cx+s*0.24, cy-s*0.16, t) }, white)
	default:
		drawEventIcon(dst, eventKind(text, i), cx, cy, s, white)
	}
}

// Event row kinds.
const (
	eventDate  = "date"
	eventPlace = "place"
	eventTime  = "time"
)

var (
	timeRe = regexp.MustCompile(`(?i)\b\d{1,2}(:\d{2})?\s*(am|pm)\b|\b\d{1,2}:\d{2}\b|\bsaa\s+\d|\bnoon\b|\bmidnight\b`)
	dateRe = regexp.MustCompile(`(?i)\b(mon|tue|tues|wed|thu|thur|thurs|fri|sat|sun|monday|tuesday|wednesday|thursday|friday|saturday|sunday)\b|\b(jan|feb|mar|apr|jun|jul|aug|sep|sept|oct|nov|dec|january|february|march|april|june|july|august|september|october|november|december)\b|\b\d{1,2}\s+may\b|\bmay\s+\d{1,2}\b|\b\d{1,2}[/-]\d{1,2}([/-]\d{2,4})?\b|\b\d{1,2}(st|nd|rd|th)\b|\btoday\b|\btomorrow\b|\bjumamosi\b|\bjumapili\b`)
)

// eventKind reads what an event row says: a time, a date, else a place. A row with both a date and
// a time ("Sat 14 Dec, 2pm") shows the date.
func eventKind(text string, _ int) string {
	switch {
	case dateRe.MatchString(text):
		return eventDate
	case timeRe.MatchString(text):
		return eventTime
	}
	return eventPlace
}

// drawEventIcon draws a calendar, a map pin or a clock of about size s centred on cx, cy.
func drawEventIcon(dst *image.RGBA, kind string, cx, cy, s float32, c color.RGBA) {
	t := s * 0.07
	switch kind {
	case eventDate:
		w, h := s*0.5, s*0.44
		x0, y0 := cx-w/2, cy-h/2+s*0.03
		fillPath(dst, func(z *vector.Rasterizer) {
			rect(z, x0, y0, x0+w, y0+h, false)
			rect(z, x0+t, y0+h*0.32, x0+w-t, y0+h-t, true)
		}, c)
		for _, px := range []float32{x0 + w*0.28, x0 + w*0.72} {
			fillPath(dst, func(z *vector.Rasterizer) { rect(z, px-t/2, y0-s*0.07, px+t/2, y0+s*0.05, false) }, c)
		}
	case eventTime:
		R := s * 0.27
		fillPath(dst, func(z *vector.Rasterizer) {
			circle(z, cx, cy, R, false)
			circle(z, cx, cy, R-t, true)
		}, c)
		fillPath(dst, func(z *vector.Rasterizer) { thickLine(z, cx, cy, cx, cy-R*0.62, t) }, c)
		fillPath(dst, func(z *vector.Rasterizer) { thickLine(z, cx, cy, cx+R*0.5, cy, t) }, c)
	default: // a map pin with a hole
		R := s * 0.2
		py := cy - s*0.06
		fillPath(dst, func(z *vector.Rasterizer) {
			circle(z, cx, py, R, false)
			circle(z, cx, py, R*0.42, true)
		}, c)
		fillPath(dst, func(z *vector.Rasterizer) {
			z.MoveTo(cx-R*0.86, py+R*0.5)
			z.LineTo(cx, cy+s*0.3)
			z.LineTo(cx+R*0.86, py+R*0.5)
			z.ClosePath()
		}, c)
	}
}

// drawPill draws the call to action centred on a rounded pill in the brand colour, ending at bottom;
// it returns the pill's top.
func drawPill(dst *image.RGBA, f *opentype.Font, text string, x, bottom, width, unit int, accent color.RGBA) int {
	size := float64(unit) / 22
	padX, padY := int(size*1.1), int(size*0.55)
	lines, fc, size := fitLines(f, text, width-2*padX, size, 1)
	l := lines[0]
	tw := font.MeasureString(fc, l).Ceil()
	h := int(size) + 2*padY
	left := x + (width-tw-2*padX)/2
	r := image.Rect(left, bottom-h, left+tw+2*padX, bottom)
	fillRounded(dst, r, h/2, highlightFor(accent))
	d := &font.Drawer{Dst: dst, Src: image.NewUniform(color.White), Face: fc, Dot: fixed.P(left+padX, bottom-padY-int(size*0.16))}
	d.DrawString(l)
	return r.Min.Y
}

// drawHeadline draws the headline like drawBlock, optionally centred, with one accent word on a
// soft highlight in the brand colour. Without either it is drawBlock.
func drawHeadline(dst *image.RGBA, f *opentype.Font, text string, x, bottom, width int, size float64, maxLines int, accentWord string, accent color.RGBA, centred bool) int {
	word := strings.TrimSpace(accentWord)
	if word == "" && !centred {
		return drawBlock(dst, f, text, x, bottom, width, size, maxLines, color.White)
	}
	lines, fc, size := fitLines(f, text, width, size, maxLines)
	lineH := int(size * 1.18)
	top := bottom - lineH*len(lines)
	hi := highlightFor(accent)
	marked := word == ""
	for i, l := range lines {
		base := top + lineH*(i+1) - int(size*0.22)
		lx := x
		if centred {
			lx = x + (width-font.MeasureString(fc, l).Ceil())/2
		}
		if !marked {
			if a, b, ok := findWord(l, word); ok {
				x0 := lx + font.MeasureString(fc, l[:a]).Ceil()
				x1 := lx + font.MeasureString(fc, l[:b]).Ceil()
				pad := int(size * 0.14)
				fillRounded(dst, image.Rect(x0-pad, base-int(size*0.8), x1+pad, base+int(size*0.2)), int(size*0.16), hi)
				marked = true
			}
		}
		drawLine(dst, fc, l, lx, base, size, color.White)
	}
	return top
}

// findWord finds word in line as a whole word, ignoring case; it returns its byte span.
func findWord(line, word string) (int, int, bool) {
	ll, lw := strings.ToLower(line), strings.ToLower(word)
	for from := 0; from < len(ll); {
		i := strings.Index(ll[from:], lw)
		if i < 0 {
			return 0, 0, false
		}
		a, b := from+i, from+i+len(lw)
		before := a == 0 || !isWordRune(rune(ll[a-1]))
		after := b == len(ll) || !isWordRune(rune(ll[b]))
		if before && after {
			return a, b, true
		}
		from = a + 1
	}
	return 0, 0, false
}

func isWordRune(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) }

// drawCallouts draws a combo's products bottom-up: a plus marker, the product's name in bold and its
// short callout under it; it returns the top.
func drawCallouts(dst *image.RGBA, bold, reg *opentype.Font, products []string, x, bottom, width int, size float64, accent color.RGBA) int {
	icon := int(size * 1.3)
	gap := int(size * 0.55)
	between := int(size * 0.5)
	fill := highlightFor(accent)
	soft := color.RGBA{0xee, 0xee, 0xee, 0xff}
	y := bottom
	for i := len(products) - 1; i >= 0; i-- {
		name, callout := splitCallout(products[i])
		nl, nfc, nsz := fitLines(bold, name, width-icon-gap, size*1.1, 1)
		nH := int(nsz * 1.18)
		var cl []string
		var cfc font.Face
		var csz float64
		if callout != "" {
			cl, cfc, csz = fitLines(reg, callout, width-icon-gap, size*0.9, 1)
		}
		cH := int(csz * 1.18)
		h := max(icon, nH+cH*len(cl))
		top := y - h
		if len(nl) > 0 {
			drawLine(dst, nfc, nl[0], x+icon+gap, top+nH-int(nsz*0.22), nsz, color.White)
		}
		for j, l := range cl {
			drawLine(dst, cfc, l, x+icon+gap, top+nH+cH*(j+1)-int(csz*0.22), csz, soft)
		}
		mid := top + max(icon, nH)/2
		s := float32(icon)
		cx, cy := float32(x)+s/2, float32(mid)
		fillPath(dst, func(z *vector.Rasterizer) { circle(z, cx, cy, s/2, false) }, fill)
		t := s * 0.11
		white := color.RGBA{0xff, 0xff, 0xff, 0xff}
		fillPath(dst, func(z *vector.Rasterizer) { thickLine(z, cx-s*0.22, cy, cx+s*0.22, cy, t) }, white)
		fillPath(dst, func(z *vector.Rasterizer) { thickLine(z, cx, cy-s*0.22, cx, cy+s*0.22, t) }, white)
		y = top - between
	}
	return y + between
}

// drawUseBox draws a combo's small "How to use" box ending at bottom: white words on the brand
// colour darkened to 4.5:1, sized to its words; it returns the top.
func drawUseBox(dst *image.RGBA, bold, reg *opentype.Font, rows []string, x, bottom, width int, size float64, accent color.RGBA) int {
	pad := int(size * 0.7)
	inner := width - 2*pad
	type line struct {
		s  string
		fc font.Face
		sz float64
	}
	tl, tfc, tsz := fitLines(bold, "How to use", inner, size*1.05, 1)
	all := []line{{tl[0], tfc, tsz}}
	for _, r := range rows {
		ls, fc, sz := fitLines(reg, r, inner, size, 2)
		for _, l := range ls {
			all = append(all, line{l, fc, sz})
		}
	}
	w, h := 0, 2*pad
	for _, l := range all {
		w = max(w, font.MeasureString(l.fc, l.s).Ceil())
		h += int(l.sz * 1.22)
	}
	r := image.Rect(x, bottom-h, x+min(width, w+2*pad), bottom)
	fillRounded(dst, r, pad/2, highlightFor(accent))
	y := r.Min.Y + pad
	for _, l := range all {
		y += int(l.sz * 1.22)
		drawLine(dst, l.fc, l.s, x+pad, y-int(l.sz*0.26), l.sz, color.White)
	}
	return r.Min.Y
}

// drawNote draws the keyword DM note ending at bottom: a cream paper note with a strip of tape, a
// folded corner and the lead ("DM me the word" in English) over the keyword in the brand colour darkened to 4.5:1 on the
// paper; it returns the top of the tape.
func drawNote(dst *image.RGBA, bold, reg *opentype.Font, lead, keyword string, x, bottom, width, unit int, scale float64, accent color.RGBA) int {
	leadSz := float64(unit) / 24 * scale
	keySz := float64(unit) / 10 * scale
	pad := int(leadSz * 0.9)
	ll, lfc, lsz := fitLines(reg, lead, width-2*pad, leadSz, 1)
	kl, kfc, ksz := fitLines(bold, keyword, width-2*pad, keySz, 1)
	w := max(font.MeasureString(lfc, ll[0]).Ceil(), font.MeasureString(kfc, kl[0]).Ceil()) + 2*pad
	h := pad + int(lsz*0.85) + int(lsz*0.4) + int(ksz*0.95) + int(ksz*0.25) + pad*2/3
	r := image.Rect(x, bottom-h, x+min(width, w), bottom)
	off := max(2, unit/200)
	fillRounded(dst, r.Add(image.Pt(off, off)), max(2, pad/5), noteShade)
	fillRounded(dst, r, max(2, pad/5), noteFill)
	fold := float32(pad)
	fx, fy := float32(r.Max.X), float32(r.Max.Y)
	fillPath(dst, func(z *vector.Rasterizer) {
		z.MoveTo(fx-fold, fy)
		z.LineTo(fx, fy-fold)
		z.LineTo(fx-fold, fy-fold)
		z.ClosePath()
	}, noteFold)
	tapeH := max(4, pad*2/3)
	cx := (r.Min.X + r.Max.X) / 2
	tape := image.Rect(cx-r.Dx()/6, r.Min.Y-tapeH/2, cx+r.Dx()/6, r.Min.Y+tapeH/2)
	fillRounded(dst, tape, 1, highlightFor(accent))
	base := r.Min.Y + pad + int(lsz*0.85)
	d := &font.Drawer{Dst: dst, Src: image.NewUniform(noteInk), Face: lfc, Dot: fixed.P(r.Min.X+pad, base)}
	d.DrawString(ll[0])
	base += int(lsz*0.4) + int(ksz*0.95)
	d = &font.Drawer{Dst: dst, Src: image.NewUniform(inkOn(accent, noteFill)), Face: kfc, Dot: fixed.P(r.Min.X+pad, base)}
	d.DrawString(kl[0])
	return tape.Min.Y
}

// inkOn is c darkened until it reaches the 4.5:1 contrast rule as words on bg.
func inkOn(c, bg color.RGBA) color.RGBA {
	if c.A == 0 {
		c = defaultAccent
	}
	c.A = 0xff
	lb := relLuminance(bg)
	for i := 0; i < 40 && (lb+0.05)/(relLuminance(c)+0.05) < minTextContrast; i++ {
		c = color.RGBA{uint8(float64(c.R) * 0.88), uint8(float64(c.G) * 0.88), uint8(float64(c.B) * 0.88), 0xff}
	}
	return c
}

// highlightFor is the brand colour darkened until white words on it reach the 4.5:1 contrast rule.
func highlightFor(c color.RGBA) color.RGBA {
	if c.A == 0 {
		c = defaultAccent
	}
	c.A = 0xff
	for i := 0; i < 30 && 1.05/(relLuminance(c)+0.05) < minTextContrast; i++ {
		c = color.RGBA{uint8(float64(c.R) * 0.88), uint8(float64(c.G) * 0.88), uint8(float64(c.B) * 0.88), 0xff}
	}
	return c
}
