package media

import "testing"

func TestFitShots(t *testing.T) {
	scenes := []ScriptScene{{ID: "s1", Shot: ShotProductScene, Asset: 1}, {ID: "s2", Shot: ShotFootage, Asset: 1}, {ID: "s3", Shot: ShotBRoll}}
	// Only library pictures and no clips: both scenes become generated b_roll.
	got := FitShots(scenes, []string{"https://x/a.jpg"}, []string{}, []PhotoInfo{{Library: true}})
	if got[0].Shot != ShotBRoll || got[0].Asset != 0 || got[1].Shot != ShotBRoll || got[2].Shot != ShotBRoll {
		t.Fatalf("not fitted: %+v", got)
	}
	if scenes[0].Shot != ShotProductScene {
		t.Fatal("input changed")
	}
	// The storyboard does not know the clips (nil): a footage scene stays.
	if got := FitShots(scenes, nil, nil, nil); got[1].Shot != ShotFootage || got[0].Shot != ShotBRoll {
		t.Fatalf("storyboard fit: %+v", got)
	}
	// An offering photo and a clip: nothing changes.
	if got := FitShots(scenes, []string{"https://x/p.jpg"}, []string{"https://x/c.mp4"}, nil); got[0].Shot != ShotProductScene || got[1].Shot != ShotFootage {
		t.Fatalf("changed with media: %+v", got)
	}
}
