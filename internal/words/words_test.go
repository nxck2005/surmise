package words

import (
	"bytes"
	"crypto/sha256"
	_ "embed"
	"fmt"
	"slices"
	"strings"
	"testing"
)

func TestAnswerVersionOneIsFrozen(t *testing.T) {
	want := map[int]struct {
		count int
		sum   string
	}{
		4: {928, "2b56b83c111e737123ebfc54964ab1dcc15ff57da51d96a1a7da626cbbf0cee1"},
		5: {1058, "98904c6037d1ff987c21c2cf8a576f279f2e821e62e1efab3b2e975921a394fb"},
		6: {1179, "2d99cb3a77679f9a80f9278f59f5081bde9116172ea8fcba0ee679b451510252"},
	}
	if CurrentAnswerVersion != 1 {
		t.Fatalf("CurrentAnswerVersion = %d, want 1; add a snapshot instead of moving version 1", CurrentAnswerVersion)
	}
	for n, expected := range want {
		b, err := data.ReadFile(fmt.Sprintf("data/answers%d.txt", n))
		if err != nil {
			t.Fatal(err)
		}
		b = bytes.ReplaceAll(b, []byte("\r\n"), []byte("\n"))
		if got := fmt.Sprintf("%x", sha256.Sum256(b)); got != expected.sum {
			t.Errorf("length %d version 1 hash = %s, want %s", n, got, expected.sum)
		}
		count, err := AnswerCountAt(1, n)
		if err != nil {
			t.Fatal(err)
		}
		if count != expected.count {
			t.Errorf("length %d version 1 count = %d, want %d", n, count, expected.count)
		}
	}
}

func TestAnswerVersionRejectsUnknownVersion(t *testing.T) {
	if _, err := AnswerCountAt(2, 5); err == nil {
		t.Error("AnswerCountAt accepted version 2")
	}
	if _, err := AnswerAtVersion(2, 5, 0); err == nil {
		t.Error("AnswerAtVersion accepted version 2")
	}
}

// blocked is the same hand-maintained list genwords filters with. It is
// embedded here rather than in words.go because nothing at runtime needs it:
// the shipped lists are already clean, and this test is what keeps them that
// way after a regeneration.
//
//go:embed data/blocked.txt
var blockedList string

// profaneList is the other hand-maintained input, and it is enforced the other
// way round: these words must stay accepted as guesses and must never be an
// answer. Embedded here for the same reason as blockedList.
//
//go:embed data/profanity.txt
var profaneList string

// prunedList is the third hand-maintained input: answers removed by hand
// because they make poor solutions. Like profanity it is subtracted from the
// answers only. Embedded here for the same reason as blockedList.
//
//go:embed data/pruned.txt
var prunedList string

// wordsIn reads one of the hand-maintained lists, which carry section comments
// that strings.Fields alone would happily return as words.
func wordsIn(list string) []string {
	var out []string
	for line := range strings.Lines(list) {
		if i := strings.IndexByte(line, '#'); i >= 0 {
			line = line[:i]
		}
		out = append(out, strings.Fields(line)...)
	}
	return out
}

// TestListsLoad guards against a broken go:embed or a bad genwords run: the
// lists must be present, correctly sized, and self-consistent.
func TestListsLoad(t *testing.T) {
	for _, n := range Lengths {
		answers, guesses, err := Counts(n)
		if err != nil {
			t.Fatalf("length %d: %v", n, err)
		}
		if answers == 0 || guesses == 0 {
			t.Errorf("length %d: empty lists (%d answers, %d guesses)", n, answers, guesses)
		}
		if answers > guesses {
			t.Errorf("length %d: more answers (%d) than guesses (%d)", n, answers, guesses)
		}
	}
}

// The two halves of a length's vocabulary load independently: drawing an
// answer must not index the guess set, and checking a guess must not load the
// answers.
func TestListsLoadAnswersAndGuessesIndependently(t *testing.T) {
	l := &lists{length: 5}
	if l.answers != nil || l.guesses != nil {
		t.Fatal("a fresh length already has lists loaded")
	}
	answers, err := l.loadAnswers()
	if err != nil || len(answers) == 0 {
		t.Fatalf("loadAnswers: %d answers, %v", len(answers), err)
	}
	if l.guesses != nil {
		t.Error("loading answers also loaded the guess set")
	}
	guesses, err := l.loadGuesses()
	if err != nil || len(guesses) == 0 {
		t.Fatalf("loadGuesses: %d guesses, %v", len(guesses), err)
	}
	if len(l.answers) != len(answers) || l.answers[0] != answers[0] {
		t.Error("loading guesses replaced the answer list")
	}
	again, err := l.loadAnswers()
	if err != nil || len(again) != len(answers) || again[0] != answers[0] {
		t.Errorf("loadAnswers changed on the second call: %v", err)
	}
	if _, ok := guesses[Normalize("about")]; !ok {
		t.Error("the 5-letter guess set does not contain about")
	}
}

// TestEveryAnswerIsGuessable checks the invariant the whole game depends on:
// a puzzle can never have an answer the player is not allowed to type.
func TestEveryAnswerIsGuessable(t *testing.T) {
	for _, n := range Lengths {
		l, err := get(n)
		if err != nil {
			t.Fatalf("length %d: %v", n, err)
		}
		for _, a := range l.answers {
			if len(a) != n {
				t.Fatalf("length %d: answer %q has wrong length", n, a)
			}
			if _, ok := l.guesses[a]; !ok {
				t.Errorf("length %d: answer %q is not a valid guess", n, a)
			}
		}
	}
}

// TestNoBlockedWords checks that no slur is shippable, as an answer or as an
// accepted guess. A regeneration that skipped the blocklist fails here.
func TestNoBlockedWords(t *testing.T) {
	words := strings.Fields(blockedList)
	if len(words) == 0 {
		t.Fatal("data/blocked.txt is empty")
	}

	for _, n := range Lengths {
		l, err := get(n)
		if err != nil {
			t.Fatalf("length %d: %v", n, err)
		}
		for _, w := range words {
			if len(w) != n {
				continue
			}
			if _, ok := l.guesses[w]; ok {
				t.Errorf("length %d: blocked word is an accepted guess", n)
			}
		}
		// Answers are a subset of guesses, so the check above covers them; walk
		// them anyway so a broken subset invariant cannot hide a slur.
		blockedSet := make(map[string]struct{}, len(words))
		for _, w := range words {
			blockedSet[w] = struct{}{}
		}
		for _, a := range l.answers {
			if _, bad := blockedSet[a]; bad {
				t.Errorf("length %d: blocked word is a puzzle answer", n)
			}
		}
	}
}

// TestProfanityIsGuessableButNeverTheAnswer pins the distinction between the
// two hand-maintained lists. blocked.txt is subtracted from the guess lists;
// profanity.txt is subtracted only from the answers, so a player who types one
// is still told it is a real word. Collapsing the two — in either direction —
// fails here.
func TestProfanityIsGuessableButNeverTheAnswer(t *testing.T) {
	profane := wordsIn(profaneList)
	if len(profane) == 0 {
		t.Fatal("data/profanity.txt is empty")
	}

	profaneSet := make(map[string]struct{}, len(profane))
	for _, w := range profane {
		profaneSet[w] = struct{}{}
	}

	var checked int
	for _, n := range Lengths {
		l, err := get(n)
		if err != nil {
			t.Fatalf("length %d: %v", n, err)
		}
		for _, a := range l.answers {
			if _, bad := profaneSet[a]; bad {
				t.Errorf("length %d: %q is profanity and must not be an answer", n, a)
			}
		}
		// The other half of the invariant: a profane word that ENABLE accepts
		// must stay accepted. Only words the guess list would have had anyway
		// are checked, so an entry for a length no mode reaches is not a
		// failure.
		for _, w := range profane {
			if len(w) != n {
				continue
			}
			if _, blocked := parseBlocked(blockedList)[w]; blocked {
				continue // a slur takes precedence; it is not typeable at all
			}
			if _, ok := l.guesses[w]; ok {
				checked++
			}
		}
	}
	if checked == 0 {
		t.Error("no profane word is an accepted guess — the lists have been collapsed")
	}
}

// TestPrunedWordsAreGuessesButNeverAnswers pins pruned.txt to the lists. Every
// entry was an answer once, so every one must still be accepted as a guess;
// none may be an answer again. A genwords run that ignored the file would put
// all of them back, which fails here before it can move a daily.
func TestPrunedWordsAreGuessesButNeverAnswers(t *testing.T) {
	pruned := wordsIn(prunedList)
	if len(pruned) == 0 {
		t.Fatal("data/pruned.txt is empty")
	}
	for _, w := range pruned {
		if !slices.Contains(Lengths, len(w)) {
			t.Errorf("%q has no mode of its length", w)
			continue
		}
		l, err := get(len(w))
		if err != nil {
			t.Fatalf("length %d: %v", len(w), err)
		}
		if _, ok := l.guesses[w]; !ok {
			t.Errorf("%q was pruned from the answers but is not a valid guess", w)
		}
		if _, found := slices.BinarySearch(l.answers, w); found {
			t.Errorf("%q is in pruned.txt and must not be an answer", w)
		}
	}
}

func parseBlocked(list string) map[string]struct{} {
	out := make(map[string]struct{})
	for _, w := range wordsIn(list) {
		out[w] = struct{}{}
	}
	return out
}

func TestRandomReturnsPlayableWord(t *testing.T) {
	for _, n := range Lengths {
		for range 50 {
			w, err := Random(n)
			if err != nil {
				t.Fatalf("length %d: %v", n, err)
			}
			if len(w) != n {
				t.Fatalf("Random(%d) = %q, wrong length", n, w)
			}
			if !IsValidGuess(n, w) {
				t.Fatalf("Random(%d) = %q, not a valid guess", n, w)
			}
		}
	}
}

func TestAnswerAtIsStableAndPlayable(t *testing.T) {
	for _, n := range Lengths {
		count, err := AnswerCount(n)
		if err != nil {
			t.Fatalf("length %d: %v", n, err)
		}
		if count == 0 {
			t.Fatalf("length %d: empty answer pool", n)
		}

		// Every index must name a playable word, and name the same one twice:
		// the daily depends on an index meaning the same thing everywhere.
		for _, i := range []int{0, count / 2, count - 1} {
			w, err := AnswerAt(n, i)
			if err != nil {
				t.Fatalf("AnswerAt(%d, %d): %v", n, i, err)
			}
			if len(w) != n || !IsValidGuess(n, w) {
				t.Fatalf("AnswerAt(%d, %d) = %q, not a playable answer", n, i, w)
			}
			if again, _ := AnswerAt(n, i); again != w {
				t.Fatalf("AnswerAt(%d, %d) = %q then %q, not stable", n, i, w, again)
			}
		}
	}
}

func TestAnswerAtRejectsOutOfRange(t *testing.T) {
	count, err := AnswerCount(5)
	if err != nil {
		t.Fatal(err)
	}
	for _, i := range []int{-1, count, count + 1} {
		if _, err := AnswerAt(5, i); err == nil {
			t.Errorf("AnswerAt(5, %d) succeeded, want error", i)
		}
	}
}

func TestIsValidGuessNormalizes(t *testing.T) {
	if !IsValidGuess(5, "  ABOUT ") {
		t.Error(`IsValidGuess(5, "  ABOUT ") = false, want true`)
	}
	if IsValidGuess(5, "zzzzz") {
		t.Error(`IsValidGuess(5, "zzzzz") = true, want false`)
	}
	if IsValidGuess(5, "about!") {
		t.Error(`IsValidGuess(5, "about!") = true, want false`)
	}
}

func TestUnsupportedLength(t *testing.T) {
	if SupportedLength(7) {
		t.Error("SupportedLength(7) = true, want false")
	}
	if _, err := Random(7); err == nil {
		t.Error("Random(7) succeeded, want error")
	}
}
