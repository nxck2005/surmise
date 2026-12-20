// Package game holds the rules of Surmise: puzzle state, guess validation and
// scoring. It has no knowledge of the terminal or of persistence, so the same
// state can be driven by the TUI today and by a server later.
package game

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"time"

	"github.com/nxck2005/surmise/internal/words"
)

// Status is the lifecycle of a puzzle.
type Status string

const (
	InProgress Status = "in_progress"
	Won        Status = "won"
	Lost       Status = "lost"
)

// Done reports whether the puzzle is finished, either way.
func (s Status) Done() bool { return s == Won || s == Lost }

// valid reports whether s is one of the three states a puzzle can be in. A
// decoded record is held to this because the status is not just a label: it
// decides whether a puzzle is finished, how a row is coloured and how the
// streak walks read it, and an invented value would quietly act like a loss.
func (s Status) valid() bool { return s == InProgress || s == Won || s == Lost }

// Errors returned by Guess. The UI matches on these to choose a message.
var (
	ErrFinished    = errors.New("puzzle is already finished")
	ErrWrongLength = errors.New("wrong length")
	ErrNotAWord    = errors.New("not in word list")
)

// Game is a single puzzle. It is the unit of persistence, so every field
// needed to resume play is exported and JSON-tagged.
type Game struct {
	ID     string `json:"id"`     // stable identity, unique across devices
	Length int    `json:"length"` // 4, 5 or 6

	Answer  string   `json:"answer"`
	Guesses []string `json:"guesses"`
	Marks   [][]Mark `json:"marks"` // parallel to Guesses

	MaxAttempts int    `json:"maxAttempts"`
	Status      Status `json:"status"`

	StartedAt time.Time `json:"startedAt"`
	UpdatedAt time.Time `json:"updatedAt"`
	// ElapsedMS accumulates play time across sessions, so a puzzle resumed
	// tomorrow does not report a 20-hour solve.
	ElapsedMS int64 `json:"elapsedMs"`

	// Daily is the UTC date this puzzle is the daily for, "2006-01-02", and is
	// empty for an ordinary puzzle. Like Deleted it is omitempty, so a casual
	// puzzle's file is unchanged and a save written before dailies existed
	// decodes to "".
	Daily string `json:"daily,omitempty"`

	// Deleted marks a tombstone: the player removed this puzzle, and all that
	// survives is the fact that a finished puzzle sat here (see Tombstone).
	// omitempty keeps it out of every ordinary save, so a real puzzle's file is
	// unchanged and an older save decodes to false.
	Deleted bool `json:"deleted,omitempty"`

	// Custom marks a puzzle whose answer a person chose rather than one drawn
	// from the answer list: a board set by hand, by whoever handed the terminal
	// over. Like Daily and Deleted it is omitempty, so an ordinary puzzle's file
	// is unchanged and a save written before custom puzzles existed decodes to
	// false.
	//
	// It is what CountsForStats reads, and it is why a custom answer may sit
	// outside the guess list — see Guess.
	Custom bool `json:"custom,omitempty"`

	// Challenge identifies a board reproduced from a shareable challenge code.
	// A live game keeps the canonical code so it can be copied after a resume.
	// A tombstone keeps an empty ChallengeInfo as an origin marker while dropping
	// the code, since the code can be used to recover the deleted answer.
	Challenge *ChallengeInfo `json:"challenge,omitempty"`

	// Room marks a finished round played in an online room (see RoomInfo).
	// Like Challenge it is omitempty, so every other puzzle's file is
	// unchanged, and an older version simply ignores the key — it reads a
	// room round as an ordinary finished puzzle.
	Room *RoomInfo `json:"room,omitempty"`

	// Schema is the version of the save format this record was written with.
	// The store stamps it on every write and refuses to read a number it does
	// not know, so a breaking change to the format can never silently misread
	// an older or newer file. Zero means "written before the tag existed" and
	// stays valid forever; see docs/UPGRADING.md for the compatibility rule.
	Schema int `json:"schema"`
}

// ChallengeInfo is persisted challenge metadata. The pointer itself is the
// origin marker; Code is omitted on a tombstone so deleting a puzzle does not
// retain a reproducible form of its answer.
type ChallengeInfo struct {
	Code string `json:"code,omitempty"`
}

// CountsForStats reports whether a puzzle belongs in the player's figures.
//
// A custom answer was chosen by a person rather than drawn, so its
// attempts, its time and its win or loss say something about the person who set
// it as much as the person who played it. It is kept and listed like any other
// puzzle; it simply does not move the numbers.
//
// A room round is left out too: its word was drawn by a server and its time
// ran on a shared clock, and a race among friends is not a solo puzzle. Like
// a custom puzzle it is listed and reviewable and moves no figure.
//
// This is the only place that judgement is made: including custom puzzles again
// is deleting the one condition below.
func (g *Game) CountsForStats() bool { return !g.Custom && g.Room == nil }

// Tombstone returns what is left of a puzzle once it is deleted: enough to
// place it in the sequence of play, and nothing about how it was played. The
// answer, the guesses and the marks are dropped, so deleting really does
// destroy the record.
//
// Streaks are runs of wins over finished puzzles in time order, so removing a
// loss outright would silently merge the runs either side of it and inflate the
// longest streak. Keeping the status and the timestamp is what lets
// stats.Compute know a loss happened here without knowing anything else.
//
// Daily is kept for the same reason one step further out: the daily streak is
// indexed by calendar date rather than by completion order, so a deleted day
// that forgot which day it was would leave a hole indistinguishable from a day
// never played — and the runs either side of a deleted daily loss would merge
// exactly as they used to for an ordinary one. It says which day, never how it
// went beyond the status.
//
// Custom is kept for the mirror of that reason. A custom puzzle is left out of
// every figure, so a tombstone that forgot it was custom would read as an
// ordinary loss and break a streak the live puzzle never touched — deleting a
// puzzle that never counted would lower the longest streak.
func (g *Game) Tombstone() *Game {
	return &Game{
		ID:        g.ID,
		Length:    g.Length,
		Status:    g.Status,
		UpdatedAt: g.UpdatedAt,
		Daily:     g.Daily,
		Custom:    g.Custom,
		Challenge: challengeTombstone(g.Challenge),
		Room:      roomTombstone(g.Room),
		Deleted:   true,
	}
}

func challengeTombstone(info *ChallengeInfo) *ChallengeInfo {
	if info == nil {
		return nil
	}
	return &ChallengeInfo{}
}

func roomTombstone(info *RoomInfo) *RoomInfo {
	if info == nil {
		return nil
	}
	return &RoomInfo{}
}

// attemptsFor returns how many guesses a word of length n allows. The genre
// settled on six for five letters; the shorter and longer modes scale with it
// so difficulty stays roughly even.
func attemptsFor(n int) int { return n + 1 }

// lettersOnly reports whether w is the shape every stored word has: lowercase
// ASCII letters, one per tile. Words come from the embedded lists or from a
// player typing, and both are normalized to this form before they are saved;
// anything else is a hand edit or an imported file. Letting it through would
// put terminal control bytes back on the board one tile at a time, since a
// guess is drawn byte by byte and an answer is drawn on the result.
func lettersOnly(w string) bool {
	for i := 0; i < len(w); i++ {
		if w[i] < 'a' || w[i] > 'z' {
			return false
		}
	}
	return true
}

// validDaily reports whether d is the exact form a daily label is written in:
// empty for an ordinary puzzle, or a real calendar date. The label is drawn on
// the board header, in the browse list and on the result card, so it cannot be
// free text. time.Parse is what refuses an impossible day as well as a
// malformed one.
func validDaily(d string) bool {
	if d == "" {
		return true
	}
	_, err := time.Parse(time.DateOnly, d)
	return err == nil
}

// New starts a puzzle of the given length with a randomly chosen answer.
func New(length int) (*Game, error) {
	answer, err := words.Random(length)
	if err != nil {
		return nil, err
	}
	id, err := newID()
	if err != nil {
		return nil, err
	}
	return NewFrom(id, answer, length)
}

// NewFrom starts a puzzle from an id and an answer the caller has already
// decided on, for deterministic sources — today, the daily, whose id and answer
// are both derived from its date.
//
// It validates rather than draws: everything New would have chosen is supplied,
// so the only thing left to do is refuse an id, answer or length that could not
// have come from a real puzzle.
func NewFrom(id, answer string, length int) (*Game, error) {
	now := time.Now().UTC()
	g := &Game{
		ID:          id,
		Length:      length,
		Answer:      words.Normalize(answer),
		MaxAttempts: attemptsFor(length),
		Status:      InProgress,
		StartedAt:   now,
		UpdatedAt:   now,
	}
	if err := g.Validate(); err != nil {
		return nil, err
	}
	// Validate is about internal consistency and knows nothing of the word
	// lists; an answer nobody could ever type would make the puzzle unwinnable.
	if !words.IsValidGuess(length, g.Answer) {
		return nil, fmt.Errorf("game: answer %q is not a valid word", answer)
	}
	return g, nil
}

// NewCustom starts a puzzle from an answer a person chose: the secret word of a
// custom puzzle. The id is drawn like any other random puzzle's, because
// there is nothing deterministic to reproduce here — the word came from a human,
// not from a seed.
//
// Unlike NewFrom it does not require the answer to be in the guess list. That is
// the whole point of the "ignore word list" choice on the way in: a name or a
// word the list does not carry is allowed, and Guess accepts it in return (see
// there). What it still refuses is a word no board could hold — the wrong
// length, or anything that is not a plain letter — because the tiles and the
// on-screen keyboard have nowhere to put it.
//
// Whether an off-list word is allowed at all is the caller's decision, not this
// constructor's: the custom screen checks words.IsValidGuess itself unless the
// player has asked it not to.
func NewCustom(answer string, length int) (*Game, error) {
	w := words.Normalize(answer)
	if !lettersOnly(w) {
		return nil, fmt.Errorf("game: answer %q must be letters only", answer)
	}
	id, err := newID()
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	g := &Game{
		ID:          id,
		Length:      length,
		Answer:      w,
		MaxAttempts: attemptsFor(length),
		Status:      InProgress,
		StartedAt:   now,
		UpdatedAt:   now,
		Custom:      true,
	}
	if err := g.Validate(); err != nil {
		return nil, err
	}
	return g, nil
}

// newID returns a random UUID (version 4), formatted canonically. It is
// hand-rolled rather than pulled from a dependency for the same reason the
// theme reader is: sixteen random bytes and six bit-twiddles do not warrant a
// module.
func newID() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("game: generate id: %w", err)
	}
	return FormatID(b, 4), nil
}

// FormatID renders sixteen bytes as a canonical UUID string of the given
// version. It is exported because a derived id — a daily's, computed from its
// date — is built elsewhere but must look like every other id on disk, and the
// byte layout is worth having in exactly one place.
//
// The version nibble is the caller's to set (newID sets 4 for random ids;
// derived ids use 8, the "custom" version, which is what a hashed id honestly
// is); this only stamps the variant and formats.
func FormatID(b [16]byte, version byte) string {
	b[6] = b[6]&0x0f | version<<4
	b[8] = b[8]&0x3f | 0x80 // variant 10
	// Written straight into the final 36 bytes: hex.EncodeToString plus a
	// nine-part concatenation allocated an intermediate buffer and copies, and
	// daily and challenge id derivation call this on every validation/read.
	const digits = "0123456789abcdef"
	var out [36]byte
	j := 0
	for i := 0; i < 16; i++ {
		switch i {
		case 4, 6, 8, 10:
			out[j] = '-'
			j++
		}
		out[j] = digits[b[i]>>4]
		out[j+1] = digits[b[i]&0x0f]
		j += 2
	}
	return string(out[:])
}

// ValidID reports whether an id may be persisted as a puzzle's identity: the
// sixteen lowercase hex characters older saves carry, or the canonical
// lowercase UUID that replaced them (version 4 for random puzzles, version 8
// for derived ones).
//
// It is deliberately exact rather than a general "safe filename" rule — an id
// is a persistence key, and a shape that has never been handed out should not
// start being accepted merely because it survives a path join. Lowercase-only
// is load-bearing on case-insensitive filesystems: an uppercase spelling of
// the same UUID would be a different string on Linux and the same file on
// macOS and Windows, and the store can only promise one of those readings.
//
// The shape is checked by hand rather than by a regular expression. This runs
// once per record in every scan — a list, a restore's duplicate check, a new
// board's code check — and a regexp match on ten thousand file names costs
// milliseconds where these comparisons cost microseconds.
//
// This is a storage rule, not a display one: Code hashes any string at all.
// An id read off a save or a backup is about to become a filename (in the
// JSON store) or a key suffix (in the browser's), so every path that turns an
// id into either goes through here. An id that could climb out of the puzzle
// directory is refused before it is joined to anything.
func ValidID(id string) bool {
	switch len(id) {
	case 16:
		return lowerHex(id)
	case 36:
		return id[8] == '-' && id[13] == '-' && id[18] == '-' && id[23] == '-' &&
			lowerHex(id[0:8]) && lowerHex(id[9:13]) && lowerHex(id[14:18]) &&
			lowerHex(id[19:23]) && lowerHex(id[24:])
	}
	return false
}

// lowerHex reports whether s is nothing but the lowercase hex digits, and is
// not empty.
func lowerHex(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

// codeSpace is how many distinct codes exist: six decimal digits.
const codeSpace = 1_000_000

// Code is the short, human-facing form of a puzzle id: six digits, derived by
// hashing, e.g. "042317".
//
// It is a label, never a key. Code is not injective — six digits is a space of
// a million, so a long history will eventually show two puzzles the same code —
// so nothing may look a puzzle up by it. The id remains the only identity.
//
// Deriving it by hashing rather than by counting means it depends on nothing
// but the puzzle itself. That is what lets a puzzle be deleted without
// disturbing any other puzzle's code, and it is also what will let a daily
// puzzle — whose id is derived deterministically from its date — show every
// player the same code, with nothing to coordinate.
//
// It accepts any id, including the 16-hex ids written before puzzles carried
// UUIDs, so old saves need no migration.
func Code(id string) string {
	n := CodeNumber(id)
	// Six digits, zero padded, without fmt: the row of a list or a daily's
	// three modes asks for this on every frame, and %06d allocates and
	// reflects its way to the same six characters.
	var b [6]byte
	for i := len(b) - 1; i >= 0; i-- {
		b[i] = '0' + byte(n%10)
		n /= 10
	}
	return string(b[:])
}

// CodeNumber is the numeric value behind Code. Callers that only ask whether
// two ids share a code — the random puzzle's collision check over every saved
// id — can keep or sort numbers instead of allocating a six-byte string and
// hashing strings in a map for every record.
func CodeNumber(id string) uint32 {
	sum := sha256.Sum256([]byte(id))
	return uint32(binary.BigEndian.Uint64(sum[:8]) % codeSpace)
}

// Guess plays a word. It returns ErrNotAWord or ErrWrongLength for input the
// player should correct, leaving the game untouched, so a rejected guess never
// costs an attempt.
func (g *Game) Guess(word string) error {
	// The attempt count is checked as well as the status, so a record that
	// somehow has no attempts left can never take another guess.
	if g.Status.Done() || len(g.Guesses) >= g.MaxAttempts {
		return ErrFinished
	}

	w := words.Normalize(word)
	if len(w) != g.Length {
		return ErrWrongLength
	}
	// The answer is always typeable, whatever the list says. For every drawn
	// puzzle the second condition is dead weight, because every answer is also a
	// valid guess; for a custom puzzle set with "any word" on it is
	// the difference between a puzzle and an unwinnable one. It reveals nothing
	// that was not already true: an answer has always been a word the player
	// could type.
	if !words.IsValidGuess(g.Length, w) && w != g.Answer {
		return ErrNotAWord
	}

	g.Guesses = append(g.Guesses, w)
	g.Marks = append(g.Marks, Score(w, g.Answer))
	g.UpdatedAt = time.Now().UTC()

	switch {
	case w == g.Answer:
		g.Status = Won
	case len(g.Guesses) >= g.MaxAttempts:
		g.Status = Lost
	}
	return nil
}

// Attempts is the number of guesses played so far.
func (g *Game) Attempts() int { return len(g.Guesses) }

// Remaining is the number of guesses left.
func (g *Game) Remaining() int { return max(g.MaxAttempts-len(g.Guesses), 0) }

// MaxElapsedMS is the largest elapsed time a saved puzzle may hold. It is the
// same physical bound store.MaxPlaytimeMS is held to: milliseconds multiplied
// by time.Millisecond overflow a time.Duration past this figure, and the
// profile's totals and averages — which sum Elapsed() — would turn into
// nonsense. No install reaches it, so it is a validity rule for what may be
// decoded or hand-edited, not a limit on play.
const MaxElapsedMS = int64(math.MaxInt64) / int64(time.Millisecond)

// Elapsed is total play time, including the session currently in progress if
// one has been started with AddElapsed.
func (g *Game) Elapsed() time.Duration {
	return time.Duration(g.ElapsedMS) * time.Millisecond
}

// AddElapsed records time spent on this puzzle. The UI calls it when leaving
// the board so that idle time between sessions is not counted.
func (g *Game) AddElapsed(d time.Duration) {
	if d <= 0 {
		return
	}
	add := d.Milliseconds()
	if g.ElapsedMS >= MaxElapsedMS || add >= MaxElapsedMS-g.ElapsedMS {
		g.ElapsedMS = MaxElapsedMS
	} else {
		g.ElapsedMS += add
	}
	g.UpdatedAt = time.Now().UTC()
}

// LetterStates returns the best mark seen so far for each letter guessed,
// which is what the on-screen keyboard displays. Correct beats Present beats
// Absent, so a letter never appears to downgrade as the game goes on.
//
// It is FillLetterStates with a map of its own, for callers that have none to
// reuse.
func (g *Game) LetterStates() map[byte]Mark {
	states := make(map[byte]Mark, 26)
	g.FillLetterStates(states)
	return states
}

// FillLetterStates fills dst with the best mark seen so far for each letter
// guessed. The canonical loop lives here so LetterStates and a caller that
// keeps a map of its own cannot drift apart.
//
// dst is cleared first. It is meant to be a map a caller holds and refills, and
// a letter left over from the board it was last filled from would be a mark for
// a guess this game never made — so the clearing is part of the contract rather
// than the caller's job.
func (g *Game) FillLetterStates(dst map[byte]Mark) {
	clear(dst)
	for i, guess := range g.Guesses {
		for j := range guess {
			c := guess[j]
			if prev, ok := dst[c]; !ok || g.Marks[i][j] > prev {
				dst[c] = g.Marks[i][j]
			}
		}
	}
}

// Validate checks that a decoded Game is internally consistent. The store uses
// it to reject corrupt or hand-edited save files rather than crashing later.
//
// It is also where an id is held to ValidID. Every constructor and every
// store's read and write path runs through here, so a Game that exists at all
// is one whose id can be persisted; there is no way to hold an unsafe identity
// and discover the problem only at Save. The message quotes the id rather than
// splicing it in raw: a hand-edited or imported id may contain control
// characters, and errors are rendered on the error line. %q escapes them.
func (g *Game) Validate() error { // ElapsedMS is multiplied by time.Millisecond, so even a tombstone must
	// stay inside the duration range. The marker normally discards this field,
	// but a record arriving from an archive still passes through here first.
	if g.ElapsedMS < 0 || g.ElapsedMS > MaxElapsedMS {
		return fmt.Errorf("game: elapsedMs %d is out of range", g.ElapsedMS)
	}

	// A tombstone has been stripped of everything the rest of these checks are
	// about, so only its identity is left to check.
	if g.Deleted {
		if !ValidID(g.ID) {
			return fmt.Errorf("game: %q is not a valid puzzle id", g.ID)
		}
		if !words.SupportedLength(g.Length) {
			return fmt.Errorf("game: unsupported length %d", g.Length)
		}
		if !g.Status.valid() {
			return fmt.Errorf("game: unknown status %q", g.Status)
		}
		return nil
	}
	if g.Challenge != nil && g.Challenge.Code == "" {
		return errors.New("game: challenge code is empty")
	}
	if g.Challenge != nil && (g.Custom || g.Daily != "") {
		return errors.New("game: challenge has another puzzle origin")
	}
	if g.Room != nil {
		if err := validRoom(g); err != nil {
			return err
		}
	}

	switch {
	case !ValidID(g.ID):
		return fmt.Errorf("game: %q is not a valid puzzle id", g.ID)
	case !words.SupportedLength(g.Length):
		return fmt.Errorf("game: unsupported length %d", g.Length)
	case len(g.Answer) != g.Length:
		return fmt.Errorf("game: answer %q does not match length %d", g.Answer, g.Length)
	case !lettersOnly(g.Answer):
		return fmt.Errorf("game: answer %q is not lowercase letters", g.Answer)
	case !validDaily(g.Daily):
		return fmt.Errorf("game: daily %q is not a date", g.Daily)
	case len(g.Guesses) != len(g.Marks):
		return fmt.Errorf("game: %d guesses but %d marks", len(g.Guesses), len(g.Marks))
	case g.MaxAttempts != attemptsFor(g.Length):
		return fmt.Errorf("game: maxAttempts %d does not match %d letters", g.MaxAttempts, g.Length)
	// The guess count is bounded by the same invariant, and it is the half that
	// actually reaches the screen. The composer's height ladder sizes a frame
	// from MaxAttempts (see boardLayout.rows via gameScreen.layout) while the
	// board draws one row per guess, so a record holding more guesses than the
	// board allows is sized as though it would not and drawn as though it
	// would: a frame thousands of rows tall, whose top rows — the panel's title
	// rule and its close box — the renderer discards. Guess cannot produce one,
	// so the only route is a hand-edited save or an imported backup, and both
	// arrive through this function.
	//
	// With the bound here, a valid record is O(length²) bytes and the per-record
	// cap in store has nothing left to catch. That is the point: the cap is
	// still checked, but no record can reach it.
	case len(g.Guesses) > g.MaxAttempts:
		return fmt.Errorf("game: %d guesses but maxAttempts is %d", len(g.Guesses), g.MaxAttempts)
	case !g.Status.valid():
		return fmt.Errorf("game: unknown status %q", g.Status)
	}
	for i, guess := range g.Guesses {
		if len(guess) != g.Length || len(g.Marks[i]) != g.Length {
			return fmt.Errorf("game: guess %d has wrong length", i)
		}
		if !lettersOnly(guess) {
			return fmt.Errorf("game: guess %d %q is not lowercase letters", i, guess)
		}
		for _, m := range g.Marks[i] {
			if m < Absent || m > Correct {
				return fmt.Errorf("game: guess %d has mark %d, want 0-%d", i, m, Correct)
			}
		}
		// The marks are what Score says, so the board can never show colours
		// the answer does not give.
		if !marksMatch(guess, g.Answer, g.Marks[i]) {
			return fmt.Errorf("game: guess %d marks do not match the answer", i)
		}
		// The answer ends a puzzle, so it can only be the last guess.
		if guess == g.Answer && i != len(g.Guesses)-1 {
			return fmt.Errorf("game: guess %d is the answer but play went on", i)
		}
	}
	return validOutcome(g)
}

// validOutcome holds the status to the guesses, the same rule Guess follows:
// a won puzzle ends on the answer; a lost one used every attempt without it;
// one in progress has an attempt left. Without this a record could say "in
// progress" with no attempts left, take one more guess, and then never save
// again. A room round is the one exception: its clock can end it, so it can be
// lost with attempts left.
func validOutcome(g *Game) error {
	solved := len(g.Guesses) > 0 && g.Guesses[len(g.Guesses)-1] == g.Answer
	switch g.Status {
	case Won:
		if !solved {
			return errors.New("game: won without the answer")
		}
	case Lost:
		if solved {
			return errors.New("game: lost with the answer")
		}
		if g.Room == nil && len(g.Guesses) != g.MaxAttempts {
			return fmt.Errorf("game: lost after %d of %d guesses", len(g.Guesses), g.MaxAttempts)
		}
	case InProgress:
		if solved || len(g.Guesses) >= g.MaxAttempts {
			return errors.New("game: in progress but already over")
		}
	}
	return nil
}
