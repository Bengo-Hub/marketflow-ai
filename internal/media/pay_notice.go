package media

import (
	"image"
	"image/color"
	"regexp"
	"strings"
)

// Payment pop-ups (owner decision 241, 2026-12-05): a scene that shows a phone receiving a
// payment shows the business's own phone screenshot when it has one (screens.go). Otherwise our
// compositor draws a plain "Payment received" notification with the real price and generic
// styling, no operator name or logo, and it goes on the phone's blank screen exactly as a
// screenshot would. The image model never draws it, so no invented amount, brand or writing
// reaches an ad. With no real price the notice shows no amount.

// PayNoticeID is the id of the drawn notification among the screenshots.
const PayNoticeID = "pay_notice"

// payWords find a scene whose phone shows a payment arriving.
var payWords = regexp.MustCompile(`(?i)\b(payments? (received|confirmation|notification|alert|pop-?up|message)|paid|received (the )?(money|payment)|m-?pesa (message|notification|confirmation|alert)|money (comes|coming|arrives?) in|confirmation (message|sms|text))\b`)

// payScene reports a scene whose phone shows a payment arriving.
func payScene(sc ScriptScene) bool {
	return sceneDevice(sc) == DevicePhone && payWords.MatchString(sc.Visual)
}

// payingWords find a scene about a buyer paying by phone (owner, 2026-12-05: hadia's M-Pesa
// scene showed a matatu ride with a phone in someone's hand, nothing about paying). The marks'
// neutral words ("mobile money") are here too, since a generated scene's visual has them.
var payingWords = regexp.MustCompile(`(?i)\b(m-?pesa|stk( push)?|lipa na|mobile (money|payments?)|pay(s|ing)? (by|with|via|on|using|through) (the |their |her |his |a )?(phone|mobile|m-?pesa|mobile money)|pay by phone|phone payments?|till number|paybill|payment (prompt|request|pop-?up)|enters? (the |their |her |his )?(m-?pesa )?pin)\b`)

// payingScene reports a scene about paying by phone, the buyer's side; a phone receiving a
// payment (payScene) has the drawn notice instead.
func payingScene(sc ScriptScene) bool {
	return !payScene(sc) && payingWords.MatchString(sc.Visual+" "+sc.Caption+" "+sc.Voiceover)
}

// payScenePrompt is the still prompt of a paying scene drawn from a shared payment picture: a
// new real photo of a buyer's hand holding the phone with its payment open, in the scene's own
// setting (the business's counter or the buyer's home), the screen kept as in the picture.
func payScenePrompt(format, delivery, visual string, palette [][3]int, who Who) string {
	base := "Make a new real photo from the reference picture: a customer's hand, with five fingers, holds a smartphone like the one in the reference, " +
		"its screen lit, facing the customer and the right way up, with the same mobile payment screen as in the reference, sharp and in focus, in this scene: " + visual
	return StillPrompt(format, delivery, withStillCues(base, palette, who))
}

// payAmount is the amount line from the end card's price ("KES 850"); "" when there is none.
func payAmount(o *Overlay) string {
	if o == nil {
		return ""
	}
	return strings.TrimSpace(o.Price)
}

// PayNoticeScreen draws a phone lock screen with one plain payment notification: a dark screen,
// the time, and a light card reading "Payment received" with the amount when there is one.
func PayNoticeScreen(amount string, w, h int) (*image.RGBA, error) {
	bold, reg, err := fonts()
	if err != nil {
		return nil, err
	}
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	// A dark, slightly lighter at the top, lock screen.
	for y := 0; y < h; y++ {
		v := uint8(38 - 20*y/max(1, h))
		for x := 0; x < w; x++ {
			img.SetRGBA(x, y, color.RGBA{v, v, v + 6, 0xff})
		}
	}
	unit := min(w, h)
	white := color.RGBA{0xff, 0xff, 0xff, 0xff}
	drawBlock(img, reg, "09:41", unit/10, h/6, w-unit/5, float64(unit)/5, 1, white)

	// The notification card.
	margin := unit / 16
	card := image.Rect(margin, h/4, w-margin, h/4+unit/2)
	fillRounded(img, card, unit/24, color.RGBA{0xf4, 0xf4, 0xf6, 0xf2})
	pad := unit / 20
	inner := card.Dx() - 2*pad
	grey, ink := color.RGBA{0x55, 0x58, 0x60, 0xff}, color.RGBA{0x12, 0x14, 0x18, 0xff}
	drawBlock(img, reg, "Now", card.Min.X+pad, card.Min.Y+pad+unit/16, inner, float64(unit)/22, 1, grey)
	drawBlock(img, bold, "Payment received", card.Min.X+pad, card.Min.Y+pad+unit/7, inner, float64(unit)/13, 1, ink)
	if amount != "" {
		drawBlock(img, bold, amount, card.Min.X+pad, card.Min.Y+pad+unit/4+unit/14, inner, float64(unit)/8, 1, ink)
	}
	return img, nil
}

// anyFits reports whether one of the downloaded screenshots suits the device.
func anyFits(shots []Screenshot, sizes map[string]image.Point, device string) bool {
	for _, s := range shots {
		if size, ok := sizes[s.ID]; ok && s.ID != PayNoticeID && fitsDevice(s, size, device) {
			return true
		}
	}
	return false
}
