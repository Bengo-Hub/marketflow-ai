package team

import (
	"fmt"
	"strings"
)

// Beat matching and real footage (owner, 2026-12-03). Lessons from the reference ads the owner
// shared (the Digitika holiday UGC ad and the owner's own remix of it, and the Forever distributor
// clips):
//   - every picture shows what the voice says at that moment (home, a laptop, the list of
//     courses, a robot, the place), so the ad is easy to follow with or without sound;
//   - pictures change every 2 to 4 seconds;
//   - real footage of the business's place, cut in exactly when the voice names the place, makes
//     the whole ad believable (the owner's remix did this and it worked);
//   - when the voice names a place, the viewer is taken there: the street that leads to it, the
//     way in, then the place full of the people it serves (missing in both reference ads, wanted).
// These rules are for every business and every kind of ad.

// beatRule is the writer's beat-by-beat rule, added to every video script task.
const beatRule = "\nBEATS: Write the voiceover as beats of 2 to 4 seconds (about 6 to 12 spoken words each); every scene is one beat, " +
	"so a scene's voiceover is short and the picture changes with each new idea. Each scene's visual shows exactly what its own words say " +
	"at that moment: when the voice says home, show the home; when it names a device, a dish, a product or a task, show that thing being used; " +
	"when it lists what is offered, give each item its own short beat showing it being done; when it says the result, show the person enjoying it. " +
	"Never put a generic picture under specific words.\n" +
	"PLACE JOURNEY: When the voiceover names where the business is (a street, a building, a floor, a shop, a town), give that line two or three short " +
	"beats in the order a visitor travels: the street or road that leads there with real local life, the way in (the building front, the stairs or the door, " +
	"no readable signs), then inside, busy with the people it serves doing what they came for (for example a parent walking in with their children to the " +
	"front desk, children learning at the tables, a customer being served at the counter). Show the place in use, never an empty room, unless the words " +
	"are about the room itself.\n" +
	"OPENING: The first beat is a person who belongs to the audience, in their own setting, with the hook in the audience's own words and language mix " +
	"(for a Kenyan audience a short Swahili or Sheng question works well, then simple English). A presenter scene says it to camera; any other scene shows " +
	"that person in the moment the hook describes.\n" +
	"CLOSE: The last spoken beats say where to come and how to reach the business, in that order (place, then the WhatsApp or call action), while the " +
	"end card shows the real contacts.\n"

// footageTask lists what the owner's clips show, so real moments land on the right beats.
func footageTask(info []FootageInfo) string {
	if len(info) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("\nREAL FOOTAGE you can use (owner_footage, asset = the clip number). Real footage of the business always beats a generated " +
		"picture for the same beat: use a clip's moment on the beat whose words match it, set start_s to that moment's start, and keep the scene " +
		"no longer than the moment (at most 4 seconds). Use the clip of the place exactly on the beat that names the place, and the street clip on the " +
		"beat before it. Never put a clip's moment under words it does not match, and use a moment at most once.\n")
	for _, fi := range info {
		if fi.Index <= 0 {
			continue
		}
		fmt.Fprintf(&b, "Clip %d", fi.Index)
		if n := strings.TrimSpace(fi.Name); n != "" {
			fmt.Fprintf(&b, ", %s", trimTo(n, 120))
		}
		if fi.Seconds > 0 {
			fmt.Fprintf(&b, " (%.0f s)", fi.Seconds)
		}
		if d := strings.TrimSpace(fi.Description); d != "" {
			fmt.Fprintf(&b, ": %s", trimTo(d, 400))
		}
		b.WriteString("\n")
		for i, s := range fi.Scenes {
			if i == 12 {
				break
			}
			fmt.Fprintf(&b, "  - %.1f to %.1f s: %s", s.StartS, s.EndS, trimTo(s.Label, 80))
			if says := strings.TrimSpace(s.Says); says != "" {
				fmt.Fprintf(&b, " (heard: %q)", trimTo(says, 160))
			}
			b.WriteString("\n")
		}
	}
	return b.String()
}

// fitFootageStarts keeps each scene's start_s inside its clip and only on owner_footage scenes.
func fitFootageStarts(v *VideoScript, info []FootageInfo) {
	length := map[int]float64{}
	for _, fi := range info {
		length[fi.Index] = fi.Seconds
	}
	for i := range v.Scenes {
		s := &v.Scenes[i]
		if s.Shot != "owner_footage" || s.StartS < 0 {
			s.StartS = 0
			continue
		}
		if l := length[s.Asset]; l > 0 && s.StartS >= l {
			s.StartS = 0
		}
	}
}
