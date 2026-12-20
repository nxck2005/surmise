package store

import (
	"fmt"
	"sort"
	"strings"
	"sync/atomic"
	"unicode/utf8"

	"github.com/nxck2005/surmise/internal/brand"
	"github.com/nxck2005/surmise/internal/game"
)

// KV is a flat string-to-string store with no directories and no atomic rename
// — that is, a browser's localStorage, which is what this exists for.
//
// The methods are synchronous and return no context, because Store's are.
// localStorage fits that; IndexedDB would not, and adopting it later means
// changing Store itself rather than writing another KV.
type KV interface {
	// Get returns the value for a key, and whether it was there at all. A
	// missing key is not an error.
	Get(key string) (string, bool)
	// Set writes a value. It errors when the backing store refuses — a browser
	// raises QuotaExceededError when its origin allowance is full, and Set
	// reports that as an error wrapping ErrFull.
	Set(key, value string) error
	// Delete removes a key. Removing a key that is not there is not an error.
	Delete(key string) error
	// Keys returns every key present, in no particular order.
	Keys() []string
}

// KVStore is a Store over a KV.
//
// It holds exactly the bytes JSON holds, under a key instead of a path, so the
// two are the same history in two places and the tombstone rules come from one
// codec (see codec.go). Nothing here is browser-specific; the browser part is
// the KV it is given, so all of this is testable on any platform.
type KVStore struct {
	kv     KV
	writes atomic.Uint64 // see Writes
}

// Writes reports how many puzzle writes this store has made; see store.Writes.
func (s *KVStore) Writes() uint64 { return s.writes.Load() }

// KVStore has to satisfy both Store and the preferences pair the UI looks for
// by type assertion (see settingsStore in internal/ui/app.go). That assertion
// fails silently — settings simply stop persisting — so the requirement is
// pinned here, where dropping a method is a compile error instead.
var _ interface {
	Store
	Writes
	Settings() Settings
	SaveSettings(Settings) error
	Rooms() []RoomEntry
	SaveRooms([]RoomEntry) error
} = (*KVStore)(nil)

// NewKV wraps a KV as a Store.
func NewKV(kv KV) *KVStore { return &KVStore{kv: kv} }

// The key space is versioned from the start. Nothing reads v1 as anything but a
// literal today; it is there so a later format can live beside this one rather
// than having to guess at what an unprefixed key holds. The product name comes
// from brand, never from a literal, like every other user-visible string.
var (
	kvPuzzlePrefix = brand.Name + "/v1/puzzle/"
	kvSettingsKey  = brand.Name + "/v1/settings"
)

func kvPuzzleKey(id string) string { return kvPuzzlePrefix + id }

// puzzleIDFromKey reports whether a storage key names a puzzle record, and
// returns the id it names. It is the key-space counterpart of JSON's
// puzzleIDFromName: both All and IDs use it, so a foreign key — the settings
// blob, a key from a future version, a hand-planted suffix — is not a puzzle to
// either of them.
func puzzleIDFromKey(key string) (string, bool) {
	id, ok := strings.CutPrefix(key, kvPuzzlePrefix)
	return id, ok && game.ValidID(id)
}

func (s *KVStore) Save(g *game.Game) error {
	s.writes.Add(1)
	b, err := encodeRecord(g)
	if err != nil {
		return err
	}
	return s.kv.Set(kvPuzzleKey(g.ID), string(b))
}

// Load returns a playable puzzle. A tombstone is reported as ErrNotFound: it is
// a record of the sequence of play, not a puzzle, and nothing may resume one.
func (s *KVStore) Load(id string) (*game.Game, error) {
	g, err := s.load(id)
	if err != nil {
		return nil, err
	}
	if g.Deleted {
		return nil, ErrNotFound
	}
	return g, nil
}

// load reads whatever is stored, tombstones included. Only Delete and All,
// which have to see deletions, use it directly.
//
// The id is checked before it is concatenated into a key, for the same reason
// JSON checks it before building a path: it can arrive from outside, and both
// stores promise the same accept set. A key suffix that is not a plain token
// was not written by this app.
func (s *KVStore) load(id string) (*game.Game, error) {
	if !game.ValidID(id) {
		return nil, fmt.Errorf("store: invalid puzzle id %q", id)
	}
	return s.loadKey(kvPuzzleKey(id), id)
}

// loadKey reads the value under a key the caller already has and an id it has
// already validated. All holds both from its enumeration — rebuilding the key
// and re-checking the id it just matched are both work for nothing — and every
// other path comes through load, which does the checks.
func (s *KVStore) loadKey(key, id string) (*game.Game, error) {
	v, ok := s.kv.Get(key)
	if !ok {
		return nil, ErrNotFound
	}
	if len(v) > MaxRecordBytes {
		return nil, fmt.Errorf("store: record %s is larger than %d bytes", id, MaxRecordBytes)
	}
	return decodeGame(id, []byte(v))
}

// Delete removes a puzzle, leaving a tombstone for a finished one.
//
// The rule is JSON's, for the same reason: a deleted loss still has to break a
// run of wins, or deleting it would merge the runs either side and inflate the
// longest streak. There is no atomic-write dance here because there is nothing
// to make atomic — a single key is written whole or not at all.
func (s *KVStore) Delete(id string) error {
	s.writes.Add(1)
	g, err := s.load(id)
	if err != nil {
		return err
	}
	if g.Deleted {
		return ErrNotFound
	}

	if g.Status.Done() {
		b, err := encodeTombstone(g.Tombstone())
		if err != nil {
			return err
		}
		return s.kv.Set(kvPuzzleKey(id), string(b))
	}

	return s.kv.Delete(kvPuzzleKey(id))
}

// IDs returns the id of every stored puzzle record without reading a value.
// A deleted finished puzzle is still a key, so its id stays in the list even
// though List and Load hide it.
func (s *KVStore) IDs() ([]string, error) {
	keys := s.kv.Keys()
	ids := make([]string, 0, len(keys))
	for _, k := range keys {
		if id, ok := puzzleIDFromKey(k); ok {
			ids = append(ids, id)
		}
	}
	// Keys() has no defined order — that is part of the KV contract — so the
	// id order the Store interface promises is imposed here.
	sort.Strings(ids)
	return ids, nil
}

// Exists reports whether id names a stored puzzle, matching
// HasID(IDs(), id) without enumerating every key. On localStorage that is one
// getItem instead of one key(i) call per key in the whole origin.
func (s *KVStore) Exists(id string) (bool, error) {
	if !game.ValidID(id) {
		return false, nil
	}
	_, ok := s.kv.Get(kvPuzzleKey(id))
	return ok, nil
}

// All returns every readable record, tombstones included — stats need them to
// see where a deleted puzzle broke a streak. An unreadable value is skipped
// rather than failing the whole call, so one bad record cannot lock the player
// out of their history.
func (s *KVStore) All() ([]*game.Game, error) {
	keys := s.kv.Keys()
	games := make([]*game.Game, 0, len(keys))
	for _, k := range keys {
		id, ok := puzzleIDFromKey(k)
		if !ok {
			continue
		}
		g, err := s.loadKey(k, id)
		if err != nil {
			continue
		}
		games = append(games, g)
	}
	// Keys() has no defined order, and All feeds the streak walks, which read
	// their input in order. JSON gets its order from the directory listing; give
	// this one the same determinism rather than leaving it to the browser.
	sort.Slice(games, func(i, j int) bool { return games[i].ID < games[j].ID })
	return games, nil
}

func (s *KVStore) List() ([]Summary, error) {
	games, err := s.All()
	if err != nil {
		return nil, err
	}
	return Summaries(games), nil
}

// Settings reads the saved preferences. A missing or damaged value yields the
// defaults rather than an error: a bad settings blob must never cost a puzzle.
func (s *KVStore) Settings() Settings {
	v, ok := s.kv.Get(kvSettingsKey)
	if !ok || len(v) > MaxRecordBytes {
		return Settings{}
	}
	return decodeSettings([]byte(v))
}

func (s *KVStore) SaveSettings(v Settings) error {
	b, err := encodeSettings(v)
	if err != nil {
		return err
	}
	return s.kv.Set(kvSettingsKey, string(b))
}

// Usage is how much of the KV's room is spent, counted the way a browser
// counts it against an origin's quota: the UTF-16 length of every key and every
// value. Every key counts, not only this app's — the allowance belongs to the
// origin, so a key the app did not write still takes room from its saves.
//
// It reads every value, so it costs what All costs without the decoding. The
// backup screen calls it when it opens and after a restore, never per frame.
func (s *KVStore) Usage() int {
	n := 0
	for _, k := range s.kv.Keys() {
		v, _ := s.kv.Get(k)
		n += utf16Len(k) + utf16Len(v)
	}
	return n
}

// utf16Len is a string's length in UTF-16 code units: one per rune, two for a
// rune outside the Basic Multilingual Plane. It walks bytes rather than runes
// and takes the ASCII case without decoding at all, because Usage sums this
// over every value in the origin — up to the five-million-character allowance —
// and the values are overwhelmingly ASCII.
func utf16Len(s string) int {
	n := 0
	for i := 0; i < len(s); {
		if s[i] < utf8.RuneSelf {
			n++
			i++
			continue
		}
		r, size := utf8.DecodeRuneInString(s[i:])
		if r > 0xffff {
			n += 2
		} else {
			n++
		}
		i += size
	}
	return n
}

// NewMemoryKV is a KV in a map. It is the test double, and it is also the
// fallback when a browser refuses to hand over localStorage at all — Safari
// throws on it in private mode. Falling back means the game is playable and
// forgets everything on reload, which is a better answer than a blank page.
func NewMemoryKV() KV { return memoryKV{m: map[string]string{}} }

type memoryKV struct{ m map[string]string }

func (k memoryKV) Get(key string) (string, bool) { v, ok := k.m[key]; return v, ok }
func (k memoryKV) Set(key, value string) error   { k.m[key] = value; return nil }
func (k memoryKV) Delete(key string) error       { delete(k.m, key); return nil }

func (k memoryKV) Keys() []string {
	out := make([]string, 0, len(k.m))
	for key := range k.m {
		out = append(out, key)
	}
	return out
}
