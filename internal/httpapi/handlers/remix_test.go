package handlers

import (
	"strings"
	"testing"
)

func TestParseOpenGraphReadsPreview(t *testing.T) {
	doc := `<html><head><meta property="og:title" content="Aloe tips &amp; more">
<meta property="og:description" content="Drink it daily">
<meta property="og:type" content="video.other"><meta name="description" content="other"></head><body><meta property="og:title" content="late"></body>`
	og := parseOpenGraph(doc)
	if og["og:title"] != "Aloe tips & more" || og["og:description"] != "Drink it daily" || og["og:type"] != "video.other" {
		t.Fatalf("got %v", og)
	}
}

func TestRemixPlatform(t *testing.T) {
	for host, want := range map[string]string{"www.instagram.com": "instagram", "vm.tiktok.com": "tiktok",
		"youtu.be": "youtube", "m.facebook.com": "facebook", "example.com": "other"} {
		if got := remixPlatform(host); got != want {
			t.Errorf("%s: got %s want %s", host, got, want)
		}
	}
}

func TestParseRemixStyleKeepsShapesAndKnownTactics(t *testing.T) {
	raw := "Here: {\"format\":\"vertical video\",\"hook_type\":\"question about a daily problem\",\"pacing\":\"fast\"," +
		"\"shot_order\":[\"presenter hook\",\"product close-up\",\"\",\"call to action card\"],\"tactics\":[\"educate_then_cta\",\"made_up\",\"strong_cta\"]}"
	s, ok := parseRemixStyle(raw)
	if !ok || s.HookType == "" || len(s.ShotOrder) != 3 || strings.Join(s.Tactics, ",") != "educate_then_cta,strong_cta" {
		t.Fatalf("got %+v %v", s, ok)
	}
	if _, ok := parseRemixStyle(`{"music_mood":"calm"}`); ok {
		t.Fatal("a style with no hook, pacing or scenes is not usable")
	}
}
