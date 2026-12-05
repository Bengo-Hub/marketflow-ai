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
