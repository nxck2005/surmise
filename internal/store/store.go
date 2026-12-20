// Package store persists client puzzle history.
//
// Store is shared by the native JSON and browser KV implementations. It is a
// client persistence boundary, not an authoritative leaderboard protocol:
// game.Game contains the plaintext answer and client-authored result data.
// Future network play needs a purpose-built API, though a sync cache may wrap a
// Store without changing the UI.
package store

import (
	"errors"
	"slices"
	"time"

	"github.com/nxck2005/surmise/internal/game"
)

// ErrNotFound is returned by Load for an unknown id.
var ErrNotFound = errors.New("store: puzzle not found")

// ErrFull reports a write the backing storage refused for lack of room. Only
// a browser's localStorage raises it today: an origin gets about five million
// characters, and once they are spent every save fails. The UI recognises it
// with errors.Is and tells the player why nothing is being kept, rather than
// passing on the browser's own wording. Its text is written to read after
// "browser ", which is how the browser's KV wraps it.
var ErrFull = errors.New("storage is full")

// Summary is the cheap view of a puzzle, for the browse list. It avoids
// loading and decoding every saved game just to render a menu.
type Summary struct {
	ID string
	// Code is ID's six-digit display label, derived once when the summary is
	// built. It is a pure function of ID, and deriving it per row per frame was
	// a hash on every frame of the list.
	Code      string
	Length    int
	Status    game.Status
	Attempts  int
	Elapsed   time.Duration
	UpdatedAt time.Time
	// StartedAt is when the puzzle was begun. The list files a puzzle under
	// a calendar day by it (stats.PlayDay), like the profile's calendar.
	StartedAt time.Time
	// Daily is the date this puzzle is the daily for, or empty. Carried here so
	// the browse list can label one without loading the whole game.
	Daily string
	// Custom reports a custom puzzle, whose answer a person chose. Carried
	// for the same reason as Daily: the browse list labels one, and Summary is
	// all the list ever sees.
	Custom bool
	// Challenge reports a reproducible social challenge. The list needs only
	// the origin label; the full canonical code stays on the Game.
	Challenge bool
	// Room reports a finished room round. The list labels it, like the
	// other origins.
	Room bool
}

// Store reads and writes puzzles.
type Store interface {
	// Save writes a puzzle, creating or replacing it.
	Save(g *game.Game) error
	// Load returns a puzzle by id, or ErrNotFound.
	Load(id string) (*game.Game, error)
	// Delete removes a puzzle by id, or returns ErrNotFound.
	Delete(id string) error
	// IDs returns the id of every puzzle record the store holds, tombstones
	// included, in ascending order.
	//
	// It is the identity-only read: no record is opened or decoded, so a caller
	// that only needs to know *which* puzzles exist — a fresh board's code
	// check, a restore's duplicate check, the daily screen's tombstone hunt —
	// does not pay for the history it is asking about. That cost is the whole
	// reason this method exists: All is O(records) of JSON decode, and a
	// browser pays a localStorage crossing per record on top.
	//
	// The semantics are exactly "what would All see, identity only":
	//
	//   - a record that cannot be decoded still occupies storage, so its id is
	//     returned (an unreadable file is not a licence to overwrite it);
	//   - a deleted finished puzzle's tombstone is a record, so its id is
	//     returned even though List and Load hide it;
	//   - settings and anything else that is not a puzzle this app wrote are
	//     not, and an id-shaped file or key that has never been a legal id is
	//     not either.
	//
	// Callers that need to read the puzzles want List or All; anything that
	// turns around and loads every id it was given has gained nothing.
	IDs() ([]string, error)
	// List returns summaries of all puzzles, most recently updated first.
	List() ([]Summary, error)
	// All returns every puzzle in full. Stats need the guess distribution,
	// which Summary deliberately omits.
	All() ([]*game.Game, error)
}

// Writes counts the puzzle writes a store has made through itself: every Save
// and Delete adds one, whether or not it succeeded. A reader that keeps a copy
// of All re-reads only when the count has moved, which is how the menu stays
// cheap without ever showing a history older than its own last write. Writes
// by another process (a second copy, another browser tab) are not counted.
type Writes interface {
	Writes() uint64
}

// HasID reports whether id is one of ids, which must be the ascending slice
// IDs returned. It is the lookup the readers that ask about one puzzle use, so
// a "does this exist" question costs a binary search rather than a map of the
// whole history — the daily screen's three tombstone checks and a daily's
// spent check both ask it, and both used to allocate space for every record
// on disk to answer about one.
func HasID(ids []string, id string) bool {
	_, ok := slices.BinarySearch(ids, id)
	return ok
}

// Exists reports whether id is one of the store's records, with the same
// answer HasID(IDs(), id) would give — tombstones and unreadable records
// included, invalid ids and directories excluded — without enumerating the
// whole store. JSON stats the one file; KVStore fetches the one key.
type Existser interface {
	Exists(id string) (bool, error)
}

// RecordExists answers "is this id a record in s" through Existser when the
// store implements it, and falls back to IDs otherwise (an embedded interface
// or a test double still works). The point is to keep the daily/challenge
// point checks from turning into an O(history) directory or localStorage scan.
func RecordExists(s Store, id string) (bool, error) {
	if e, ok := s.(Existser); ok {
		return e.Exists(id)
	}
	ids, err := s.IDs()
	if err != nil {
		return false, err
	}
	return HasID(ids, id), nil
}

func summarize(g *game.Game) Summary {
	return Summary{
		ID:        g.ID,
		Code:      game.Code(g.ID),
		Length:    g.Length,
		Status:    g.Status,
		Attempts:  g.Attempts(),
		Elapsed:   g.Elapsed(),
		UpdatedAt: g.UpdatedAt,
		StartedAt: g.StartedAt,
		Daily:     g.Daily,
		Custom:    g.Custom,
		Challenge: g.Challenge != nil,
		Room:      g.Room != nil,
	}
}
