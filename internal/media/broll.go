package media

import (
	"context"
	"os"
	"strings"
	"unicode"

	"go.uber.org/zap"
)

// Generic b-roll in the platform library (owner decision 261, 2026-12-05): a b_roll scene whose
// picture has no people, no product, no brand and no particular place (a sky time-lapse, rain on
// a window, abstract light, city traffic far away) is animated once and reused by every later ad
// of any tenant, as the shared sounds are (library.go). The test is strict on purpose: a scene
// that names a person, hands, the offering, a brand, a logo, a shop, a town or a country, or
// carries a setting brief, is that business's own and is never shared. Nothing else is shared.
// A library clip is copied into the ad's own folder, so purging an ad never removes it.

// brollSubjects are the subjects a shared clip may show; a generic scene names at least one.
var brollSubjects = wordSet(`sky skies cloud clouds cloudy rain rainy raindrops raindrop droplets drops drizzle
	window windows sun sunrise sunset sunlight sunbeams sunbeam dawn dusk twilight light lights bokeh abstract glow
	glowing water ocean sea waves wave river lake waterfall stream ripples forest trees tree leaves leaf grass
	field fields meadow mountain mountains hills hill desert sand dunes snow snowfall fog mist misty stars starry
	moon night fire flames smoke traffic skyline horizon landscape flowers petals texture gradient particles dust
	timelapse lapse storm lightning thunder wind breeze savanna plains bubbles ink paint colours colors shapes
	geometric lines neon reflections reflection puddle city clouds`)

// brollPeople are words that put a person in the picture.
var brollPeople = wordSet(`people person persons man men woman women child children kid kids boy boys girl girls
	baby babies family families mother father mum mom dad parent parents friend friends customer customers client
	clients owner owners worker workers staff team crowd crowds someone somebody anyone everyone he she him her his
	hers they them their we our us you your i me my hand hands finger fingers face faces eye eyes smile smiles
	smiling lady ladies guy guys gentleman student students farmer farmers vendor vendors seller sellers buyer
	buyers shopper shoppers chef chefs cook cooks waiter waitress driver drivers rider riders couple bride groom
	teen teens teenager teenagers adult adults elder elders grandmother grandfather grandma grandpa presenter actor
	actress model models silhouette silhouettes figure figures body skin hair feet foot leg legs arm arms walking
	walks dancing holding holds wearing wears pedestrians pedestrian passerby passersby audience fans player players
	doctor nurse teacher mechanic tailor barber`)

// brollOwned are words for a business's own things or a particular place.
var brollOwned = wordSet(`product products brand brands branded logo logos label labels pack packs package
	packaging bottle bottles jar jars box boxes bag bags item items offer offers offering sale sales discount price
	prices deal deals shop shops store stores storefront shopfront boutique salon restaurant cafe menu dish dishes
	meal meals sign signs signage banner banners billboard billboards poster posters screen screens phone phones app
	website text writing words caption name company business service services counter shelf shelves display
	uniform town towns village villages country countries nation market markets marketplace street streets estate
	neighbourhood neighborhood office offices home homes house houses school schools church mosque hospital clinic
	farm farms landmark landmarks flag flags map maps building buildings stall stalls kiosk mall`)

func wordSet(s string) map[string]bool {
	out := map[string]bool{}
	for _, w := range strings.Fields(s) {
		out[w] = true
	}
	return out
}

// maxBRollVisual is the longest visual line judged generic: a long line describes a particular scene.
const maxBRollVisual = 240

// brollWords are a visual line's lower-case words, apostrophes and hyphens split.
func brollWords(s string) []string {
	return strings.FieldsFunc(strings.ToLower(s), func(r rune) bool { return !unicode.IsLetter(r) })
}

// GenericBRoll reports whether a b_roll scene's visual line may be shared across tenants: it names
// a generic subject (sky, rain, light, distant traffic) and nothing that ties it to people, a
// product, a brand or a place. specific are the business's own words (its name, its town, the end
// card's headline); any of them in the line makes it the business's own. In doubt it says no.
func GenericBRoll(visual string, specific ...string) bool {
	v := strings.TrimSpace(visual)
	if v == "" || len([]rune(v)) > maxBRollVisual {
		return false
	}
	// Digits (a price, a year, an address), quotes (written words) and handles or tags.
	if strings.ContainsAny(v, "0123456789\"“”‘’@#&$%") || strings.Contains(v, "'s ") {
		return false
	}
	// A capitalised word inside a sentence is a name: a town, a country, a brand.
	start := true
	for _, f := range strings.Fields(v) {
		r := []rune(strings.TrimLeft(f, "([-"))
		if len(r) > 0 && unicode.IsUpper(r[0]) && !start {
			return false
		}
		start = strings.ContainsAny(f[len(f)-1:], ".!?:;")
	}
	words := brollWords(v)
	subject := false
	for _, w := range words {
		if brollPeople[w] || brollOwned[w] {
			return false
		}
		subject = subject || brollSubjects[w]
	}
	if !subject {
		return false
	}
	have := map[string]bool{}
	for _, w := range words {
		have[w] = true
	}
	for _, sp := range specific {
		for _, w := range brollWords(sp) {
			if len([]rune(w)) >= 3 && !brollCommon[w] && have[w] {
				return false
			}
		}
	}
	return true
}

// brollCommon are short everyday words a business name may share with a generic line ("the", "and").
var brollCommon = wordSet(`the and with for from into over under far away soft slow this that its are was`)

// brollSeconds is the length a shared clip is made at: the scene's clip length up to the next even
// second, within the clip bounds, so near lengths share one clip (the assembler holds or trims).
func brollSeconds(secs int) int {
	if secs%2 == 1 {
		secs++
	}
	return min(max(secs, MinClipSeconds), MaxClipSeconds)
}

// brollKey names a shared clip: its visual line with case and spacing evened out, the ad's
// format, the route tier and the clip length.
func brollKey(visual, format, tier string, secs int) string {
	norm := strings.Trim(strings.Join(strings.Fields(strings.ToLower(visual)), " "), " .")
	return libraryHash(LibraryVideo, norm+"|"+format+"|"+tierOr(tier), float64(secs))
}

// library is the platform library behind the ad's scene files, nil when there is none.
func (a *Ads) library() LibraryStore {
	if a == nil || a.files == nil {
		return nil
	}
	lib, _ := a.files.(LibraryStore)
	return lib
}

// neutralBRoll reports whether a scene is generic b-roll: a b_roll shot with no setting brief and
// a generic visual line. Its generated still is drawn without the brand's colours or the market's
// people (storyboard.go), so a clip made from it carries nothing of the business.
func neutralBRoll(s ScriptScene, specific ...string) bool {
	return s.Shot == ShotBRoll && strings.TrimSpace(s.Setting) == "" && GenericBRoll(s.Visual, specific...)
}

// sharedBRoll reports whether a scene's clip is generic b-roll the library may hold: a neutral
// b_roll scene animated from a generated still (never the owner's photo or a branded frame), with
// no words on its frame.
func sharedBRoll(req AdRequest, s ScriptScene, sp ScenePlan) bool {
	if sp.Work != WorkClip || sp.Frame != FrameGenerated || sp.AvoidText {
		return false
	}
	if req.PlainStills[s.ID] != "" || req.CueWords[s.ID] != "" {
		return false
	}
	return neutralBRoll(s, req.Brand, req.Place, req.EndCard.Headline, req.EndCard.Subline)
}

// brollInLibrary reports whether the library already holds the scene's clip at its planned
// length, so the plan prices it at nothing.
func (a *Ads) brollInLibrary(ctx context.Context, req AdRequest, s ScriptScene, sp ScenePlan) bool {
	lib, ok := a.library().(libraryChecker)
	if !ok || !sharedBRoll(req, s, sp) {
		return false
	}
	return lib.LibraryHas(ctx, LibraryVideo, brollKey(s.Visual, req.Format, sceneTier(req, sp), brollSeconds(clipSeconds(sp.Seconds))))
}

// brollFromLibrary writes the scene's shared clip to path when the library has one at least secs
// long: at the scene's own length first, then at the length the plan priced it at.
func (a *Ads) brollFromLibrary(ctx context.Context, req AdRequest, s ScriptScene, sp ScenePlan, secs int, path string) bool {
	lib := a.library()
	if lib == nil || !sharedBRoll(req, s, sp) {
		return false
	}
	tier := sceneTier(req, sp)
	for _, n := range []int{brollSeconds(secs), brollSeconds(clipSeconds(sp.Seconds))} {
		if n < secs {
			continue
		}
		data, ok := lib.LibraryRead(ctx, LibraryVideo, brollKey(s.Visual, req.Format, tier, n))
		if !ok {
			continue
		}
		if err := os.WriteFile(path, data, 0o600); err != nil {
			a.logger.Warn("library clip not written; making it", zap.String("scene", sp.SceneID), zap.Error(err))
			return false
		}
		return true
	}
	return false
}

// keepBRoll puts a newly made generic clip in the library for the next ad. Best effort: a failed
// write only means the next ad makes it again.
func (a *Ads) keepBRoll(ctx context.Context, req AdRequest, s ScriptScene, sp ScenePlan, secs int, path string) {
	lib := a.library()
	if lib == nil {
		return
	}
	data, err := os.ReadFile(path)
	if err != nil || len(data) == 0 || len(data) > maxLibraryVideoBytes {
		return
	}
	if err := lib.LibraryPut(context.WithoutCancel(ctx), LibraryVideo, brollKey(s.Visual, req.Format, sceneTier(req, sp), secs), data); err != nil {
		a.logger.Warn("b-roll clip not kept in the library", zap.String("scene", sp.SceneID), zap.Error(err))
	}
}
