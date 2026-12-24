package media

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"
)

// memLibrary is an audio store with a library, in memory.
type memLibrary struct {
	lib  map[string][]byte
	puts int
}

func (m *memLibrary) PutAudio(_ context.Context, tenantID uuid.UUID, versionID, name string, data []byte) (string, string, error) {
	m.puts++
	key := tenantID.String() + "/" + versionID + "-" + name + ".mp3"
	return key, "https://files.test/" + key, nil
}

func (m *memLibrary) LibraryRead(_ context.Context, kind, hash string) ([]byte, bool) {
	d, ok := m.lib[kind+"/"+hash]
	return d, ok
}

func (m *memLibrary) LibraryPut(_ context.Context, kind, hash string, data []byte) error {
	m.lib[kind+"/"+hash] = data
	return nil
}

// A cue in the platform library is copied into the ad's folder at no cost and with no provider
// call; a cue that is not there is made (here no route has a key, so it fails as before).
func TestSoundsUseTheLibrary(t *testing.T) {
	store := &memLibrary{lib: map[string][]byte{}}
	s := NewSounds(func(context.Context, string) string { return "" }, store, nil, nil)
	if s.library == nil {
		t.Fatal("the object store's library is not picked up")
	}
	secs := soundSeconds(CapSFX, librarySeconds(LibrarySFX, 1.2))
	store.lib[LibrarySFX+"/"+libraryHash(LibrarySFX, "Notification  PING", secs)] = []byte("mp3")

	res, err := s.Effect(context.Background(), SoundRequest{TenantID: uuid.New(), VersionID: "v1", Name: "s1-sfx", Prompt: "notification ping", Seconds: 1.2})
	if err != nil || res.Route != RouteLibrary || res.CostUSD != 0 || store.puts != 1 {
		t.Fatalf("library hit: %+v, %v", res, err)
	}
	if _, err := s.Effect(context.Background(), SoundRequest{TenantID: uuid.New(), VersionID: "v1", Name: "s2-sfx", Prompt: "door creak", Seconds: 1}); !errors.Is(err, ErrNoRoute) {
		t.Fatalf("library miss without a route: %v", err)
	}
}

func TestLibraryLengths(t *testing.T) {
	if librarySeconds(LibraryMusic, 31) != 35 || librarySeconds(LibraryMusic, 30) != 30 || librarySeconds(LibrarySFX, 1.26) != 1.5 {
		t.Fatal("library lengths")
	}
	if libraryHash(LibrarySFX, "A  Ping", 1) != libraryHash(LibrarySFX, "a ping", 1) || libraryHash(LibrarySFX, "a ping", 1) == libraryHash(LibraryMusic, "a ping", 1) {
		t.Fatal("library names")
	}
}

// With the library, a sound is made at the library's length, so it is quoted at that length too
// (16 December 2026: music quoted for 18.3 s was made and charged at 20 s).
func TestQuoteUsesTheLibraryLength(t *testing.T) {
	key := func(context.Context, string) string { return "k" }
	lib := NewSounds(key, &memLibrary{lib: map[string][]byte{}}, nil, nil)
	plain := NewSounds(key, nil, nil, nil)
	if plain.library != nil {
		t.Fatal("no store, no library")
	}
	got, route := lib.Quote(context.Background(), CapMusic, TierStandard, 18.3)
	if route == "" || got < 0.199 || got > 0.201 {
		t.Fatalf("library music quote: %v on %q, want 0.20 (20 s)", got, route)
	}
	if got, _ := plain.Quote(context.Background(), CapMusic, TierStandard, 18.3); got < 0.189 || got > 0.191 {
		t.Fatalf("music without a library: %v, want 0.19 (19 s)", got)
	}
	if lib.lengthFor(CapMusic, 18.3) != 20 || lib.lengthFor(CapSFX, 1.26) != 1.5 {
		t.Fatal("library lengths")
	}
}

// linkLibrary is a memLibrary that also gives links (the object store's LibraryURL).
type linkLibrary struct{ memLibrary }

func (l *linkLibrary) LibraryURL(_ context.Context, kind, hash string) (string, bool) {
	if _, ok := l.lib[kind+"/"+hash]; !ok {
		return "", false
	}
	return "https://library.test/" + kind + "/" + hash + ".mp3", true
}

// The Sound panel plays the shared transition sounds the library already holds, found under the
// names a render takes them by; one not made yet is left out, and nothing is made for a preview.
func TestSoundSamplesFromTheLibrary(t *testing.T) {
	store := &linkLibrary{memLibrary{lib: map[string][]byte{}}}
	ads := NewAds(NewVoices(keysFor(), store, nil), nil)
	cfg := DefaultAudioConfig()
	s := ads.sounds
	whoosh := libraryHash(LibrarySFX, cfg.TransitionSFX, s.lengthFor(CapSFX, minSFXSeconds))
	chime := libraryHash(LibrarySFX, cfg.RevealSFX, s.lengthFor(CapSFX, revealSFXSeconds))
	store.lib[LibrarySFX+"/"+whoosh], store.lib[LibrarySFX+"/"+chime] = []byte("mp3"), []byte("mp3")

	got := ads.SoundSamples(context.Background())
	if got.Transition != "https://library.test/sfx/"+whoosh+".mp3" || got.Reveal != "https://library.test/sfx/"+chime+".mp3" || got.Intro != "" || store.puts != 0 {
		t.Fatalf("samples = %+v (puts %d)", got, store.puts)
	}
	// The render finds the same whoosh in the library (no provider key here, so a miss would fail).
	if r, err := s.Effect(context.Background(), SoundRequest{TenantID: uuid.New(), VersionID: "v1", Name: "transition-sfx", Prompt: cfg.TransitionSFX, Seconds: minSFXSeconds}); err != nil || r.Route != RouteLibrary {
		t.Fatalf("render whoosh: %+v %v", r, err)
	}
	// A library without links gives no samples.
	if got := NewAds(NewVoices(keysFor(), &memLibrary{lib: store.lib}, nil), nil).SoundSamples(context.Background()); got != (SoundSamples{}) {
		t.Fatalf("no links: %+v", got)
	}
}
