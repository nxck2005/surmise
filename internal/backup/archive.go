// Package backup is a player's whole local install in one file.
//
// surmise keeps everything on the machine it is played on, in one copy. In the
// browser that copy is localStorage, which clearing site data destroys; on a
// desktop it is a directory nothing tells the player about. This package is
// what lets them take it with them.
//
// It does no I/O. Build takes a store and returns bytes; Apply takes bytes and
// a store and writes through it. Where those bytes come from and go to is the
// platform's business — a file on a desktop, a download in a browser — and that
// split is what keeps the whole format testable without either.
//
// The one rule everything else follows from: an archive may only ever ADD. It
// never overwrites a record, never deletes one, and never lowers a counter. So
// importing the wrong file costs the player nothing, and importing the same
// file twice changes nothing the second time.
package backup

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/nxck2005/surmise/internal/game"
	"github.com/nxck2005/surmise/internal/store"
	"github.com/nxck2005/surmise/internal/theme"
)

// Format is what every archive says it is, and it is a frozen literal.
//
// It is deliberately NOT built from brand.Name, which is the rule everything
// else user-facing follows. An archive is the one thing this app produces that
// leaves the install and outlives it: a reader that compared against the
// current name would refuse every file ever written before a rename, and the
// player would lose exactly the history the file exists to protect. So the tag
// is written down once and never changes, for the same reason internal/daily
// freezes its derivation tags. TestFormatTagIsFrozen holds it to that.
const Format = "surmise.backup"

// Version is the shape of the file, not the version of the app. A reader
// refuses anything higher: a file from a newer release may hold records this
// one would silently drop, and dropping a player's history quietly is the one
// failure this package exists to prevent.
const Version = 1

// MaxArchiveBytes bounds an archive before it is parsed. An archive is the one
// file this app invites in from outside, and a real history is a few megabytes
// at most — ten thousand records of a few kilobytes each — so the cap is far
// above any honest file while keeping a hostile one from being read and
// unmarshalled whole. The three native and browser entry points all hold
// themselves to this figure, so one number describes "too big to be a backup".
const MaxArchiveBytes = 64 << 20

// What an archive may hold, enforced by recordList and themeList as the arrays
// are decoded and by Build before it writes one out, so an archive this build
// writes is always one it can read. The limits bound the shapes a parser
// walks, not a long history — sprint mode deals boards fast enough to reach
// the record cap — so an install that is past one is told which limit it hit
// rather than handed a file that cannot be restored.
const (
	maxPuzzles = 10_000
	maxThemes  = 256
)

// Archive is the file. Records are held as raw JSON rather than decoded games
// so that they are exactly the bytes a store holds — see store.EncodeRecord.
// That is what makes an archive portable between the two stores by
// construction rather than by a conversion somebody has to keep correct.
//
// The two arrays are named slice types rather than plain slices because they
// have to count themselves as they are decoded; see decodeBounded. The JSON
// shape is unchanged and Build still writes them the way it always did.
type Archive struct {
	Format    string          `json:"format"`
	Version   int             `json:"version"`
	CreatedAt time.Time       `json:"createdAt"`
	App       string          `json:"app,omitempty"`
	Puzzles   recordList      `json:"puzzles"`
	Settings  *store.Settings `json:"settings,omitempty"`
	Themes    themeList       `json:"themes,omitempty"`
}

// recordList is the puzzles array. It exists so the record cap is applied to
// the array while it is read: json.Unmarshal into a plain []json.RawMessage
// materializes every element first and only then can Read count them, which is
// how a few megabytes naming two million empty puzzles once spent hundreds of
// times their size before the refusal. Each element is decoded and counted one
// at a time instead, and the array is refused at the element past the cap.
type recordList []json.RawMessage

func (l *recordList) UnmarshalJSON(b []byte) error {
	elems, err := decodeBounded[json.RawMessage](b, maxPuzzles, store.MaxRecordBytes, "records")
	if err != nil {
		return err
	}
	*l = elems
	return nil
}

// themeList is the themes array, bounded the same way and for the same reason.
type themeList []theme.File

func (l *themeList) UnmarshalJSON(b []byte) error {
	elems, err := decodeBounded[theme.File](b, maxThemes, maxThemeElemBytes, "themes")
	if err != nil {
		return err
	}
	*l = elems
	return nil
}

// tooManyError is the refusal a count limit produces. Build raises it for an
// archive it was about to write and the decoder raises it for one it was about
// to read, so both say the same sentence about the same limit.
type tooManyError struct {
	what string // "records" or "themes"
	n    int
	max  int
}

func (e tooManyError) Error() string {
	return fmt.Sprintf("backup: %d %s is more than a backup may hold (%d)", e.n, e.what, e.max)
}

// decodeBounded reads one JSON array without ever holding more than max
// elements, or any element longer than maxElem bytes. Both are checked before
// an element is decoded: the array is split in place, so an oversized element
// is refused while it is still a slice of the input, and nothing has been
// copied or allocated for it (audit S7, where a 60 MiB record once cost three
// times its size before the refusal).
func decodeBounded[T any](b []byte, max, maxElem int, what string) ([]T, error) {
	i := skipSpace(b, 0)
	if bytes.HasPrefix(b[i:], []byte("null")) {
		// A JSON null is a section that is not there, the same as no elements.
		return nil, nil
	}
	if i >= len(b) || b[i] != '[' {
		return nil, fmt.Errorf("backup: want an array of %s", what)
	}
	i = skipSpace(b, i+1)
	if i < len(b) && b[i] == ']' {
		return nil, nil
	}

	var out []T
	for {
		if len(out) >= max {
			return nil, tooManyError{what: what, n: max + 1, max: max}
		}
		end := skipValue(b, i, maxElem)
		if end < 0 {
			return nil, fmt.Errorf("backup: one of the %s is larger than %d bytes", what, maxElem)
		}
		var elem T
		if err := json.Unmarshal(b[i:end], &elem); err != nil {
			return nil, err
		}
		out = append(out, elem)

		i = skipSpace(b, end)
		switch {
		case i < len(b) && b[i] == ',':
			i = skipSpace(b, i+1)
		case i < len(b) && b[i] == ']':
			return out, nil
		default:
			return nil, fmt.Errorf("backup: the %s array is not well formed", what)
		}
	}
}

// skipSpace returns the index of the first byte at or after i that is not
// JSON whitespace.
func skipSpace(b []byte, i int) int {
	for i < len(b) && (b[i] == ' ' || b[i] == '\t' || b[i] == '\n' || b[i] == '\r') {
		i++
	}
	return i
}

// skipValue returns the end of the JSON value that starts at i, or -1 when it
// runs past max bytes. It only finds the boundary: strings, with their
// escapes, and nesting. Whether the bytes are valid JSON is json.Unmarshal's
// question, asked of the slice afterwards, so a malformed value fails there.
func skipValue(b []byte, i, max int) int {
	start, depth, inString := i, 0, false
	for ; i < len(b); i++ {
		if i-start >= max {
			return -1
		}
		c := b[i]
		switch {
		case inString:
			switch c {
			case '\\':
				i++
			case '"':
				inString = false
				if depth == 0 {
					return i + 1
				}
			}
		case c == '"':
			inString = true
		case c == '[' || c == '{':
			depth++
		case c == ']' || c == '}':
			if depth == 0 {
				return i // the end of a scalar, at the array's closing bracket
			}
			depth--
			if depth == 0 {
				return i + 1
			}
		case depth == 0 && (c == ',' || c == ' ' || c == '\t' || c == '\n' || c == '\r'):
			return i // the end of a scalar
		}
	}
	// A backslash on the last byte steps past the end; the slice stops there.
	i = min(i, len(b))
	if i-start > max {
		return -1
	}
	return i
}

// maxThemeElemBytes bounds one theme in the array: a body at its cap with
// every byte escaped as \u00XX, and room for the name and the keys.
const maxThemeElemBytes = 6*theme.MaxFileBytes + 1024

// checkCounts refuses a history the reader would refuse for its shape. It
// raises tooManyError so a writer and a reader say the same sentence about the
// same limit.
func checkCounts(records, themes int) error {
	if records > maxPuzzles {
		return tooManyError{what: "records", n: records, max: maxPuzzles}
	}
	if themes > maxThemes {
		return tooManyError{what: "themes", n: themes, max: maxThemes}
	}
	return nil
}

// checkSize refuses an archive the reader would refuse for its size.
//
// The counts above are what actually keep a Build output small today — ten
// thousand short records and 256 themes of 64 KiB are a few tens of megabytes
// at the absolute most — but the reader's bound is what Build owes, so it is
// checked here rather than discovered at import time.
func checkSize(n int) error {
	if n > MaxArchiveBytes {
		return fmt.Errorf("backup: this archive would be larger than %d bytes", MaxArchiveBytes)
	}
	return nil
}

// Build reads a whole install into an archive.
//
// settings and themes may be zero and nil: a platform without preferences or
// without a theme directory — the browser has no theme directory at all — puts
// nothing in those sections rather than inventing one.
func Build(s store.Store, settings store.Settings, themes []theme.File, app string, now time.Time) ([]byte, error) {
	// All, not List: tombstones are records, and internal/stats reads them to
	// tell a deleted day from a day never played. A backup that dropped them
	// would restore a history whose streaks were wrong.
	games, err := s.All()
	if err != nil {
		return nil, fmt.Errorf("backup: read puzzles: %w", err)
	}

	// Refuse an archive Read would refuse, before encoding it. A backup that
	// cannot be restored is the one failure this format exists to prevent, and
	// the player would otherwise find out only when they need it — a new
	// machine, an insurance copy. The messages name the limit and the figure.
	if err := checkCounts(len(games), len(themes)); err != nil {
		return nil, err
	}
	for i, t := range themes {
		if len(t.Body) > theme.MaxFileBytes {
			return nil, fmt.Errorf("backup: theme %d is larger than %d bytes", i+1, theme.MaxFileBytes)
		}
	}
	if settings != (store.Settings{}) {
		if err := store.ValidateSettings(settings); err != nil {
			return nil, fmt.Errorf("backup: settings: %w", err)
		}
	}

	// Sorted by id so two exports of an unchanged history are byte-identical.
	// A backup somebody diffs or checksums is worth more than one they cannot.
	sortByID(games)

	head, err := json.Marshal(struct {
		Format    string    `json:"format"`
		Version   int       `json:"version"`
		CreatedAt time.Time `json:"createdAt"`
		App       string    `json:"app,omitempty"`
	}{
		Format:    Format,
		Version:   Version,
		CreatedAt: now.UTC().Truncate(time.Second),
		App:       app,
	})
	if err != nil {
		return nil, fmt.Errorf("backup: encode archive: %w", err)
	}

	// Encode each record once and join the pieces directly rather than putting
	// them in []json.RawMessage under json.Marshal: encoding a RawMessage runs
	// appendCompact over every byte to re-validate and compact JSON that
	// store.EncodeRecord just produced.
	var settingsJSON []byte
	if settings != (store.Settings{}) {
		settingsJSON, err = json.Marshal(&settings)
		if err != nil {
			return nil, fmt.Errorf("backup: encode archive: %w", err)
		}
	}
	var themesJSON []byte
	if len(themes) > 0 {
		themesJSON, err = json.Marshal(themes)
		if err != nil {
			return nil, fmt.Errorf("backup: encode archive: %w", err)
		}
	}

	records := make([][]byte, 0, len(games))
	size := len(head) + 64 + len(settingsJSON) + len(themesJSON)
	for _, g := range games {
		b, err := store.EncodeRecord(g)
		if err != nil {
			return nil, fmt.Errorf("backup: encode %s: %w", g.ID, err)
		}
		records = append(records, b)
		size += len(b) + 1
	}
	out := make([]byte, 0, size)
	out = append(out, head[:len(head)-1]...) // everything before the closing brace
	out = append(out, `,"puzzles":[`...)
	for i, b := range records {
		if i > 0 {
			out = append(out, ',')
		}
		out = append(out, b...)
	}
	out = append(out, ']')
	if len(settingsJSON) > 0 {
		out = append(out, `,"settings":`...)
		out = append(out, settingsJSON...)
	}
	if len(themesJSON) > 0 {
		out = append(out, `,"themes":`...)
		out = append(out, themesJSON...)
	}
	out = append(out, '}')
	if err := checkSize(len(out)); err != nil {
		return nil, err
	}
	return out, nil
}

// Read parses an archive and checks every record in it before the caller is
// allowed to do anything with it.
//
// One bad record refuses the whole file, which is the opposite of what
// store.JSON.All does with a corrupt save — and deliberately so. A save that
// will not read is already the player's, and skipping it keeps the rest of
// their history reachable. An archive is data being invited in from outside,
// and half of one is not something to write into a working install.
func Read(b []byte) (*Archive, []*game.Game, error) {
	if len(b) > MaxArchiveBytes {
		return nil, nil, fmt.Errorf("backup: this file is larger than %d bytes", MaxArchiveBytes)
	}

	var a Archive
	if err := json.Unmarshal(b, &a); err != nil {
		// A count limit speaks for itself: "10001 records is more than a
		// backup may hold" is the whole answer, not a sign that this is some
		// other file. See recordList.
		var tooMany tooManyError
		if errors.As(err, &tooMany) {
			return nil, nil, tooMany
		}
		return nil, nil, fmt.Errorf("backup: this is not a %s file: %w", Format, err)
	}
	if a.Format != Format {
		if a.Format == "" {
			return nil, nil, fmt.Errorf("backup: this is not a %s file", Format)
		}
		return nil, nil, fmt.Errorf("backup: this is a %q file, not %s", a.Format, Format)
	}
	if a.Version <= 0 {
		return nil, nil, fmt.Errorf("backup: no version in this file")
	}
	if a.Version > Version {
		return nil, nil, fmt.Errorf("backup: this file is version %d and this build reads %d — update the game and try again",
			a.Version, Version)
	}
	for i, t := range a.Themes {
		if len(t.Body) > theme.MaxFileBytes {
			return nil, nil, fmt.Errorf("backup: theme %d is larger than %d bytes", i+1, theme.MaxFileBytes)
		}
	}
	// The settings section is the one part of the file with no per-field bound
	// of its own, and an archive may devote most of its 64 MiB to one string.
	// The same rules the settings store writes and reads under are applied
	// here, before Apply can fill any of them in — see store.ValidateSettings.
	if a.Settings != nil {
		if err := store.ValidateSettings(*a.Settings); err != nil {
			return nil, nil, fmt.Errorf("backup: settings: %w", err)
		}
	}

	games := make([]*game.Game, 0, len(a.Puzzles))
	seen := make(map[string]bool, len(a.Puzzles))
	for i, raw := range a.Puzzles {
		if len(raw) > store.MaxRecordBytes {
			return nil, nil, fmt.Errorf("backup: record %d is larger than %d bytes", i+1, store.MaxRecordBytes)
		}
		g, err := store.DecodeRecord(fmt.Sprintf("record %d of this backup", i+1), raw)
		if err != nil {
			return nil, nil, fmt.Errorf("backup: %w", err)
		}
		if seen[g.ID] {
			return nil, nil, fmt.Errorf("backup: record %d repeats puzzle %s; this file is not consistent",
				i+1, game.Code(g.ID))
		}
		seen[g.ID] = true
		games = append(games, g)
	}
	return &a, games, nil
}

func sortByID(games []*game.Game) {
	slices.SortFunc(games, func(a, b *game.Game) int {
		return strings.Compare(a.ID, b.ID)
	})
}
