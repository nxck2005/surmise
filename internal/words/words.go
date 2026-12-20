// Package words provides the puzzle vocabulary, compiled into the binary.
//
// Two lists exist per word length: answers, the pool puzzles are drawn from,
// and guesses, the larger set accepted as input. Every answer is also a valid
// guess. See data/SOURCES.md for provenance and tools/genwords to regenerate.
package words

import (
	"embed"
	"fmt"
	"math/rand/v2"
	"strings"
	"sync"
)

//go:embed data/answers4.txt data/answers5.txt data/answers6.txt
//go:embed data/guesses4.txt data/guesses5.txt data/guesses6.txt
//go:embed data/blocked.txt data/profanity.txt
var data embed.FS

// Lengths are the supported word lengths, in menu order. These are the game's
// difficulty modes.
var Lengths = []int{4, 5, 6}

// CurrentAnswerVersion identifies the ordered answer snapshot used for new
// deterministic challenges. A challenge code carries this number so a future
// list can be added without changing what an older code means.
const CurrentAnswerVersion = 1

type lists struct {
	length int

	// A length's answers and guess set are read and indexed independently, the
	// first time each is asked for. Reading every list for all three modes up
	// front indexed 15,000 guesses and allocated about 2.4 MB before the first
	// frame; a launch only draws an answer from one length and checks it.
	answersOnce sync.Once
	answers     []string // sorted, for indexed random selection
	answersErr  error

	guessesOnce sync.Once
	guesses     map[string]struct{} // membership only
	guessesErr  error
}

var byLen = map[int]*lists{
	4: {length: 4},
	5: {length: 5},
	6: {length: 6},
}

// loadAnswers parses only this length's answer list, once.
func (l *lists) loadAnswers() ([]string, error) {
	l.answersOnce.Do(func() {
		answers, err := readList(fmt.Sprintf("data/answers%d.txt", l.length))
		if err != nil {
			l.answersErr = err
			return
		}
		if len(answers) == 0 {
			l.answersErr = fmt.Errorf("words: empty list for length %d", l.length)
			return
		}
		l.answers = answers
	})
	return l.answers, l.answersErr
}

// loadGuesses parses only this length's guess list and builds its lookup set,
// once.
func (l *lists) loadGuesses() (map[string]struct{}, error) {
	l.guessesOnce.Do(func() {
		guessList, err := readList(fmt.Sprintf("data/guesses%d.txt", l.length))
		if err != nil {
			l.guessesErr = err
			return
		}
		if len(guessList) == 0 {
			l.guessesErr = fmt.Errorf("words: empty list for length %d", l.length)
			return
		}
		guesses := make(map[string]struct{}, len(guessList))
		for _, w := range guessList {
			guesses[w] = struct{}{}
		}
		l.guesses = guesses
	})
	return l.guesses, l.guessesErr
}

func readList(name string) ([]string, error) {
	b, err := data.ReadFile(name)
	if err != nil {
		return nil, fmt.Errorf("words: read %s: %w", name, err)
	}
	return strings.Fields(string(b)), nil
}

func forLength(n int) (*lists, error) {
	l, ok := byLen[n]
	if !ok {
		return nil, fmt.Errorf("words: unsupported length %d", n)
	}
	return l, nil
}

// get returns a length's lists with both halves loaded. The public API loads
// each half on its own (see loadAnswers/loadGuesses); the tests use this to
// compare the two lists directly.
func get(n int) (*lists, error) {
	l, err := forLength(n)
	if err != nil {
		return nil, err
	}
	if _, err := l.loadAnswers(); err != nil {
		return nil, err
	}
	if _, err := l.loadGuesses(); err != nil {
		return nil, err
	}
	return l, nil
}

// SupportedLength reports whether n is a playable word length.
func SupportedLength(n int) bool {
	for _, l := range Lengths {
		if l == n {
			return true
		}
	}
	return false
}

// Random returns a random answer of the given length.
func Random(n int) (string, error) {
	l, err := forLength(n)
	if err != nil {
		return "", err
	}
	answers, err := l.loadAnswers()
	if err != nil {
		return "", err
	}
	return answers[rand.IntN(len(answers))], nil
}

// AnswerCount is the size of the answer pool for a length. With AnswerAt it is
// what lets a caller choose an answer from a seed rather than at random, which
// is how the daily puzzle draws.
func AnswerCount(n int) (int, error) {
	return AnswerCountAt(CurrentAnswerVersion, n)
}

// AnswerCountAt is the size of one versioned answer pool. Version 1 is the
// original shipped ordering; future versions are additive snapshots rather
// than replacements for it.
func AnswerCountAt(version, n int) (int, error) {
	if version != 1 {
		return 0, fmt.Errorf("words: unsupported answer version %d", version)
	}
	l, err := forLength(n)
	if err != nil {
		return 0, err
	}
	answers, err := l.loadAnswers()
	if err != nil {
		return 0, err
	}
	return len(answers), nil
}

// AnswerAt returns the i'th answer of the given length. The lists are sorted and
// shipped in the binary, so the same index gives every player the same word.
//
// Reducing a seed to an index is the caller's job, so that the whole derivation
// of a daily answer stays in one place; an index out of range is a bug there
// rather than something to wrap around silently.
func AnswerAt(n, i int) (string, error) {
	return AnswerAtVersion(CurrentAnswerVersion, n, i)
}

// AnswerAtVersion returns an answer from a frozen ordered snapshot.
func AnswerAtVersion(version, n, i int) (string, error) {
	if version != 1 {
		return "", fmt.Errorf("words: unsupported answer version %d", version)
	}
	l, err := forLength(n)
	if err != nil {
		return "", err
	}
	answers, err := l.loadAnswers()
	if err != nil {
		return "", err
	}
	if i < 0 || i >= len(answers) {
		return "", fmt.Errorf("words: answer index %d out of range for length %d", i, n)
	}
	return answers[i], nil
}

// IsValidGuess reports whether word is accepted as a guess. Input is
// normalized, so callers may pass any casing or surrounding space.
func IsValidGuess(n int, word string) bool {
	l, err := forLength(n)
	if err != nil {
		return false
	}
	guesses, err := l.loadGuesses()
	if err != nil {
		return false
	}
	_, ok := guesses[Normalize(word)]
	return ok
}

// Normalize puts a word into the canonical form used by the lists.
func Normalize(word string) string {
	return strings.ToLower(strings.TrimSpace(word))
}

// Counts returns the number of answers and guesses for a length, for stats and
// diagnostics.
func Counts(n int) (answers, guesses int, err error) {
	l, err := forLength(n)
	if err != nil {
		return 0, 0, err
	}
	a, err := l.loadAnswers()
	if err != nil {
		return 0, 0, err
	}
	g, err := l.loadGuesses()
	if err != nil {
		return 0, 0, err
	}
	return len(a), len(g), nil
}
