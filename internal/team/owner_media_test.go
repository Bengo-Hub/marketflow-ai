package team

import (
	"strings"
	"testing"
)

// The writer is told to plan scenes from the owner's media only when asked, and product scenes
// only when there is a product photo.
func TestOwnerMediaTask(t *testing.T) {
	if ownerMediaTask(VideoScriptRequest{Photos: 2}) != "" {
		t.Fatal("task added without OwnerScenes")
	}
	task := ownerMediaTask(VideoScriptRequest{OwnerScenes: true, Photos: 2, Footage: 1})
	for _, want := range []string{"product_clip", "product_scene", "move", "owner_footage", "b_roll"} {
		if !strings.Contains(task, want) {
			t.Errorf("task misses %q: %s", want, task)
		}
	}
	brandOnly := ownerMediaTask(VideoScriptRequest{OwnerScenes: true, Photos: 2, BrandPhotos: 2})
	if strings.Contains(brandOnly, "product_scene") {
		t.Fatalf("product scenes offered without a product photo: %s", brandOnly)
	}
}

// A product_scene without a product photo becomes b-roll; moves are trimmed.
func TestFitOwnerScenes(t *testing.T) {
	v := VideoScript{Scenes: []Scene{
		{Shot: "product_scene", Asset: 3, Move: "  slow orbit  "},
		{Shot: "product_clip", Move: strings.Repeat("x", 200)},
	}}
	fitOwnerScenes(&v, VideoScriptRequest{Photos: 2})
	if v.Scenes[0].Shot != "product_scene" || v.Scenes[0].Asset != 0 || v.Scenes[0].Move != "slow orbit" {
		t.Fatalf("scene 1 %+v", v.Scenes[0])
	}
	if len([]rune(v.Scenes[1].Move)) != maxMove {
		t.Fatalf("move not trimmed: %d", len(v.Scenes[1].Move))
	}
	fitOwnerScenes(&v, VideoScriptRequest{Photos: 1, BrandPhotos: 1})
	if v.Scenes[0].Shot != "b_roll" {
		t.Fatalf("product scene kept without a product photo: %+v", v.Scenes[0])
	}
	if f := ownerMediaNote(v, VideoScriptRequest{OwnerScenes: true, Photos: 1}); f != nil {
		t.Fatalf("note with a product clip in the script: %+v", f)
	}
}

// fitTemplate keeps product_scene as a template shot.
func TestFitTemplateKeepsProductScene(t *testing.T) {
	v := VideoScript{Scenes: []Scene{{Shot: "product_scene", Asset: 1}, {Shot: "end_card"}}}
	fitTemplate(&v, 1, 0, false)
	if v.Scenes[0].Shot != "product_scene" {
		t.Fatalf("shot %s", v.Scenes[0].Shot)
	}
}
