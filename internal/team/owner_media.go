package team

import (
	"fmt"
	"strings"
)

// Owner media scenes (owner, 2026-12-03): an ad made from the owner's own photos and clips used to
// show each photo as a still with a slow zoom and each clip as shot, which looked like a slideshow
// although the voice-over was good. With OwnerScenes the writer plans real scenes around them;
// marketflow-ai's media pipeline makes them (media/owner_media.go). The voice-over rules do not
// change.

// maxMove caps a scene's camera move; a longer one is model drift and is cut.
const maxMove = 80

// ownerMediaTask tells the writer how to turn the owner's photos and clips into scenes.
func ownerMediaTask(in VideoScriptRequest) string {
	if !in.OwnerScenes || in.Photos+in.Footage == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("\nMake real scenes from the owner's photos and clips, never a slideshow of them. ")
	if product := in.Photos - min(max(in.BrandPhotos, 0), in.Photos); product > 0 {
		b.WriteString("A product_clip scene brings the owner's product photo to life with a camera move: set move to one short move " +
			"(for example \"slow orbit\", \"push-in to the label\", \"low angle tilt up\", \"dolly past\", \"rack focus from the background\"), " +
			"a different move for each product_clip. The product and its label stay exactly as photographed. ")
		b.WriteString("A product_scene puts the real product from the photo (asset) into the place its visual line describes, " +
			"such as in use, on a shelf at the shop or in a customer's hands; use it for one or two scenes where the product meets its buyer. ")
	}
	if in.Footage > 0 {
		b.WriteString("An owner_footage scene takes the best moment of the clip; keep it 2 to 5 seconds and write its visual line as what the clip shows. ")
	}
	b.WriteString("Mix them with b_roll cutaways so that no two scenes in a row look alike, use at most two product_clip scenes in a row " +
		"and give every scene one clear idea. The voiceover is written as before.")
	return b.String()
}

// fitOwnerScenes keeps product_scene scenes only where there is a product photo to draw from, and
// cuts camera moves to size. Without OwnerScenes a product_scene is still made (a still of the
// product in its setting).
func fitOwnerScenes(v *VideoScript, in VideoScriptRequest) {
	product := in.Photos - min(max(in.BrandPhotos, 0), in.Photos)
	for i := range v.Scenes {
		s := &v.Scenes[i]
		if s.Shot == "product_scene" && product <= 0 {
			s.Shot = "b_roll"
			s.Asset = 0
		}
		if s.Shot == "product_scene" && s.Asset > product {
			s.Asset = 0
		}
		s.Move = strings.TrimSpace(s.Move)
		if r := []rune(s.Move); len(r) > maxMove {
			s.Move = string(r[:maxMove])
		}
	}
}

// ownerMediaNote is the finding shown when the owner asked for scenes from their media and the
// script still shows none of them moving (for the review list).
func ownerMediaNote(v VideoScript, in VideoScriptRequest) *Finding {
	if !in.OwnerScenes || in.Photos == 0 {
		return nil
	}
	for _, s := range v.Scenes {
		if s.Shot == "product_clip" || s.Shot == "product_scene" {
			return nil
		}
	}
	return &Finding{Severity: "low", Issue: fmt.Sprintf("The script shows none of your %d photos as a scene.", in.Photos),
		Fix: "Change a scene's shot to Product or Product in a scene to use your photos."}
}
