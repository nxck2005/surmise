package daily

import (
	"crypto/sha256"
	"strconv"

	"github.com/nxck2005/surmise/internal/game"
)

// idVersion names the id derivation. Unlike seedVersion it may never be
// changed: the id is the key a daily is stored under, so a new one would orphan
// every daily already on disk and hand two versions of the app different codes
// for the same day.
//
// It carries no product name on purpose. This is a wire-format tag, not
// branding, and the two must not be confused: a name that appears in a hash is
// a name that can never be changed again. Renaming the project must never reach
// this string, which is why internal/daily does not import internal/brand and
// why TestDerivationTagsAreFrozen pins the literal.
const idVersion = "daily-id-v1"

// ID is the puzzle id for a day's puzzle in a mode.
//
// It is derived from public inputs only — never from the seed. That is what
// lets every player name the same puzzle, lets the id survive a change of
// Source, and lets an already-played daily be found on disk without asking any
// Source for anything (which is the whole of the offline story: resuming and
// reviewing never touch the network).
//
// The result is UUID-shaped like every other id, using version 8 — the
// "custom" version — since that is honestly what a derived id is.
func ID(d Day, length int) string {
	// Built in a stack buffer rather than with fmt.Appendf: ParseDay/ID run
	// through ValidateGame on every daily record decode and on every daily
	// screen refresh, and fmt's reflection and the date's Format allocation
	// were most of the cost of a 16-byte derivation.
	var msg [64]byte
	b := append(msg[:0], idVersion...)
	b = append(b, '|')
	b = appendDay(b, d)
	b = append(b, '|')
	b = strconv.AppendInt(b, int64(length), 10)
	sum := sha256.Sum256(b)
	var id [16]byte
	copy(id[:], sum[:16])
	return game.FormatID(id, 8)
}
