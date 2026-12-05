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
