package media

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"math"
	"strings"

	"github.com/Bengo-Hub/httpware/objectstore"
)

// The platform media library (owner, 2026-12-05): an asset that is not about one business, such
// as a sound effect ("notification ping") or a music bed for a mood, is generated once, kept in
// the platform's library and reused by every later ad of every tenant, instead of paying the
// provider again for a duplicate. The library is content addressed: the file's name is a hash of
// what it is (the kind, the normalised prompt and the length), so finding one is a single
// existence check and no index can drift. A hit is copied into the ad's own folder, so purging
// an ad never removes a library file. Anything that carries a business's own words, people,
// products or voice is never put in the library.

// TypeMediaLibrary holds the platform's shared generated assets: public (a provider may fetch
// them by link) and cached long, since a library file never changes under its name.
const TypeMediaLibrary = "media-library"

// libraryOwner is the library's owner segment in object keys.
const libraryOwner = "platform"

// maxLibraryBytes caps a library read.
const maxLibraryBytes = 32 << 20

func init() {
	objectstore.Register(objectstore.MediaType{
		Name: TypeMediaLibrary, Public: true, MaxBytes: maxLibraryBytes,
		Allowed: []string{"audio/mpeg"}, CacheControl: "public, max-age=31536000, immutable",
	})
}

// Library kinds.
const (
	LibrarySFX   = "sfx"
	LibraryMusic = "music"
)

// LibraryStore keeps the platform's shared assets.
type LibraryStore interface {
	// LibraryRead returns a library file's bytes; ok is false when there is none (or on any error).
	LibraryRead(ctx context.Context, kind, hash string) (data []byte, ok bool)
	// LibraryPut stores a library file under its hash.
	LibraryPut(ctx context.Context, kind, hash string, data []byte) error
}

// libraryKey is a library file's object key: marketflow/platform/media-library/<kind>/<hash>.mp3.
func (o ObjectStore) libraryKey(kind, hash string) (string, error) {
	return o.S.Key(objectstore.Owner{TenantID: libraryOwner}, TypeMediaLibrary, kind, hash+".mp3")
}

// LibraryRead implements LibraryStore.
func (o ObjectStore) LibraryRead(ctx context.Context, kind, hash string) ([]byte, bool) {
	if o.S == nil || !o.S.Enabled() {
		return nil, false
	}
	key, err := o.libraryKey(kind, hash)
	if err != nil {
		return nil, false
	}
	if ok, err := o.S.Exists(ctx, key); err != nil || !ok {
		return nil, false
	}
	r, _, _, err := o.S.Open(ctx, key)
	if err != nil {
		return nil, false
	}
	defer r.Close()
	data, err := io.ReadAll(io.LimitReader(r, maxLibraryBytes+1))
	if err != nil || len(data) == 0 || len(data) > maxLibraryBytes {
		return nil, false
	}
	return data, true
}

// LibraryPut implements LibraryStore.
func (o ObjectStore) LibraryPut(ctx context.Context, kind, hash string, data []byte) error {
	if o.S == nil || !o.S.Enabled() {
		return fmt.Errorf("media: object storage is not configured")
	}
	key, err := o.libraryKey(kind, hash)
	if err != nil {
		return err
	}
	return o.S.Put(ctx, key, data, "audio/mpeg")
}

// librarySeconds is the length a shared asset is made at: a cue to the half second, music up to
// the next 5 seconds (the mix ends the music with the ad, so a slightly longer bed fits many ads).
func librarySeconds(kind string, seconds float64) float64 {
	if kind == LibraryMusic {
		return math.Ceil(seconds/5) * 5
	}
	return math.Round(seconds*2) / 2
}

// libraryHash names a shared asset: its kind, its prompt with case and spacing evened out, and
// its length.
func libraryHash(kind, prompt string, seconds float64) string {
	norm := strings.Join(strings.Fields(strings.ToLower(prompt)), " ")
	h := sha256.Sum256([]byte(fmt.Sprintf("%s|%s|%.1f", kind, norm, seconds)))
	return hex.EncodeToString(h[:16])
}

// libraryKind is the library kind of a sound capability.
func libraryKind(cap Capability) string {
	if cap == CapMusic {
		return LibraryMusic
	}
	return LibrarySFX
}

// RouteLibrary marks a sound taken from the platform library: no provider call, no cost.
const RouteLibrary = "library"
