package store

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/nxck2005/surmise/internal/brand"
	"github.com/nxck2005/surmise/internal/game"
)

// JSON stores one file per puzzle under a directory.
//
// One file per puzzle keeps writes small (the game is saved after every guess)
// and means a single corrupt file costs one puzzle rather than the whole
// history. Writes go to a temp file and are renamed into place, so a crash
// mid-write cannot leave a half-written save. They are not synced to the disk;
// see writeFileAtomic for what that does and does not cost.
//
// There is deliberately no index and no counter: a puzzle's displayed code is
// derived from its own id (see game.Code), so the store allocates nothing that
// deleting a puzzle could leave a hole in. An older install may still have a
// meta.json holding the retired puzzle counter; it is simply never read.
type JSON struct {
	dir    string
	writes atomic.Uint64 // see Writes
}

// Writes reports how many puzzle writes this store has made; see store.Writes.
func (s *JSON) Writes() uint64 { return s.writes.Load() }

var _ Writes = (*JSON)(nil)

const puzzleDir = "puzzles"

// MaxRecordBytes bounds one stored puzzle or settings file. A real record is a
// few kilobytes at most — attempts are length+1, so even the longest board
// holds seven short words — and the cap is what stops a planted or hand-edited
// file from being read whole into memory before the codec can refuse it.
// internal/backup holds individual archive records to the same figure, so one
// constant describes a record everywhere.
const MaxRecordBytes = 64 << 10

// DefaultDir is where puzzles live: ~/.config/surmise on Linux, and the
// platform equivalent elsewhere.
func DefaultDir() (string, error) {
	base, err := os.UserConfigDir()
	if err != nil {
		return "", fmt.Errorf("store: locate config dir: %w", err)
	}
	return filepath.Join(base, brand.Name), nil
}

// NewJSON opens (and creates if needed) a store rooted at dir.
func NewJSON(dir string) (*JSON, error) {
	s := &JSON{dir: dir}
	// 0700: the data directory belongs to the player alone. The files inside
	// carry 0600; a fresh install should not open the directory wider than the
	// records it holds. Directories that already exist keep whatever mode they
	// had — tightening those is a policy a user chooses, not a silent
	// side effect of opening the app.
	if err := os.MkdirAll(filepath.Join(dir, puzzleDir), 0o700); err != nil {
		return nil, fmt.Errorf("store: create %s: %w", dir, err)
	}
	return s, nil
}

// PuzzleDir is where an install's puzzles live. Every opened install has it,
// so its absence is how a read-only command tells a new install apart.
func PuzzleDir(dir string) string { return filepath.Join(dir, puzzleDir) }

// pathFor names a puzzle's file. It is checked because an id is about to be
// joined into a path, and an id can arrive from outside — a crafted backup, a
// hand-edited save. Without this, an id like "../settings" writes
// settings.json next door to the puzzle directory. The codec refuses such an
// id on its own read and write paths too; this is the layer that makes the
// refusal hold even for a caller that reaches the store directly.
func (s *JSON) pathFor(id string) (string, error) {
	if !game.ValidID(id) {
		return "", fmt.Errorf("store: invalid puzzle id %q", id)
	}
	return filepath.Join(s.dir, puzzleDir, id+".json"), nil
}

func (s *JSON) Save(g *game.Game) error {
	s.writes.Add(1)
	b, err := encodeRecord(g)
	if err != nil {
		return err
	}
	path, err := s.pathFor(g.ID)
	if err != nil {
		return err
	}
	return writeFileAtomic(path, b)
}

// Load returns a playable puzzle. A tombstone is reported as ErrNotFound: it is
// a record of the sequence of play, not a puzzle, and nothing may resume one.
func (s *JSON) Load(id string) (*game.Game, error) {
	g, err := s.load(id)
	if err != nil {
		return nil, err
	}
	if g.Deleted {
		return nil, ErrNotFound
	}
	return g, nil
}

// load reads whatever is on disk, tombstones included. Only Delete and All,
// which have to see deletions, use it directly.
func (s *JSON) load(id string) (*game.Game, error) {
	path, err := s.pathFor(id)
	if err != nil {
		return nil, err
	}
	return s.loadFile(path, id, false)
}

// loadFile reads one record from a path the caller has already built and an id
// the caller has already validated — which is what All has after filtering the
// directory names. load is the outside-facing version that runs pathFor first;
// this is the one a scan uses so ten thousand records do not re-check an id
// that came from a file name this package wrote and the filter just accepted.
func (s *JSON) loadFile(path, id string, listedRegular bool) (*game.Game, error) {
	var (
		b       []byte
		release func()
		err     error
	)
	if listedRegular {
		b, release, err = readRegularRecord(path)
		if release != nil {
			defer release()
		}
	} else {
		b, err = readLimited(path)
	}
	if errors.Is(err, fs.ErrNotExist) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("store: read puzzle %s: %w", id, err)
	}
	return decodeGame(id, b)
}

var recordBufPool = sync.Pool{New: func() any {
	b := make([]byte, 0, 2048)
	return &b
}}

func readRegularRecord(path string) ([]byte, func(), error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, nil, err
	}
	defer f.Close()

	info, err := f.Stat()
	if err != nil {
		return nil, nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, nil, fmt.Errorf("%s is not a regular file", filepath.Base(path))
	}
	if size := info.Size(); size > MaxRecordBytes {
		return nil, nil, fmt.Errorf("%s is larger than %d bytes", filepath.Base(path), MaxRecordBytes)
	}
	bp := recordBufPool.Get().(*[]byte)
	buf := *bp
	buf = buf[:0]
	if cap(buf) < 512 {
		buf = make([]byte, 0, 2048)
	}
	for {
		if len(buf) == cap(buf) {
			next := max(cap(buf)*2, 512)
			if next > MaxRecordBytes+1 {
				next = MaxRecordBytes + 1
			}
			nb := make([]byte, len(buf), next)
			copy(nb, buf)
			buf = nb
			*bp = buf
		}
		n, rerr := f.Read(buf[len(buf):cap(buf)])
		buf = buf[:len(buf)+n]
		if len(buf) > MaxRecordBytes {
			*bp = buf[:0]
			recordBufPool.Put(bp)
			return nil, nil, fmt.Errorf("%s is larger than %d bytes", filepath.Base(path), MaxRecordBytes)
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			*bp = buf[:0]
			recordBufPool.Put(bp)
			return nil, nil, rerr
		}
	}
	*bp = buf
	return buf, func() {
		*bp = buf[:0]
		recordBufPool.Put(bp)
	}, nil
}

// readLimited reads a file that is supposed to hold one record, refusing
// anything over MaxRecordBytes rather than pulling it all into memory first.
// The one-byte overshoot is how "exactly at the limit" is told from "over it"
// without a second read. A file that does not exist comes back as the open
// error, so callers can still recognise fs.ErrNotExist.
//
// A file that is not a plain one is refused before it is opened. Opening a
// FIFO for reading blocks until a writer appears, and a planted one would hang
// every scan that read it — startup, the menu, the profile, the list — so the
// mode has to be the warning. The check is repeated on the descriptor because
// a file swapped between the stat and the open is the one thing the first
// check cannot see; on a platform where that swap can block, closing it would
// need an O_NONBLOCK open, which is deliberately not done here. The theme
// reader carries the same accepted window (see theme.readThemeFile).
func readLimited(path string) ([]byte, error) {
	before, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if !before.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is not a regular file", filepath.Base(path))
	}
	return readLimitedRegular(path)
}

// readLimitedRegular is readLimited for a path a directory listing has already
// said is a regular file. It skips the pre-open stat — one metadata call per
// record, on a scan that opens all of them — and keeps the descriptor check,
// which is the one that catches a file replaced between the listing and the
// open. Callers pass true only when the directory entry itself said regular: a
// symlink or an entry of unknown type still takes readLimited's stat, so the
// FIFO defence holds for every path that could be one.
func readLimitedRegular(path string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is not a regular file", filepath.Base(path))
	}

	b, err := io.ReadAll(io.LimitReader(f, MaxRecordBytes+1))
	if err != nil {
		return nil, err
	}
	if len(b) > MaxRecordBytes {
		return nil, fmt.Errorf("%s is larger than %d bytes", filepath.Base(path), MaxRecordBytes)
	}
	return b, nil
}

// Delete removes a puzzle.
//
// A *finished* puzzle is not unlinked but overwritten with its Tombstone: the
// answer and the guesses go, and a five-field marker stays in their place. That
// is what stops deleting a loss from merging the win runs either side of it and
// inflating the longest streak (see stats.Compute). The rewrite goes through
// writeFileAtomic like every other write, so a crash mid-delete leaves either
// the puzzle or the tombstone, never a half-written file.
//
// An unfinished puzzle is unlinked outright: streaks ignore in-progress
// puzzles, so a tombstone for one would record nothing.
func (s *JSON) Delete(id string) error {
	s.writes.Add(1)
	g, err := s.load(id)
	if err != nil {
		return err
	}
	if g.Deleted {
		return ErrNotFound
	}

	if g.Status.Done() {
		return s.saveTombstone(g.Tombstone())
	}

	path, err := s.pathFor(id)
	if err != nil {
		return err
	}
	if err := os.Remove(path); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return ErrNotFound
		}
		return fmt.Errorf("store: delete puzzle %s: %w", id, err)
	}
	return nil
}

// saveTombstone writes the marker in the puzzle's place. The encoding is shared
// with the browser store; see codec.go.
func (s *JSON) saveTombstone(g *game.Game) error {
	b, err := encodeTombstone(g)
	if err != nil {
		return err
	}
	path, err := s.pathFor(g.ID)
	if err != nil {
		return err
	}
	return writeFileAtomic(path, b)
}

// puzzleIDFromName reports whether a directory entry names a puzzle record, and
// returns the id it names. Both All and IDs go through it, so the two cannot
// disagree about what a puzzle in the directory is: a name that is not a plain
// id this app could have written is not one, and neither is a directory.
//
// A file whose *contents* will not decode is still a record here — it occupies
// the name, and an identity that exists must not read as absent (see IDs).
func puzzleIDFromName(e fs.DirEntry) (string, bool) {
	if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
		return "", false
	}
	id := strings.TrimSuffix(e.Name(), ".json")
	return id, game.ValidID(id)
}

// readDir lists the puzzle directory, treating a missing one as empty — the
// state every install is in before its first save.
func (s *JSON) readDir() ([]fs.DirEntry, error) {
	entries, err := os.ReadDir(filepath.Join(s.dir, puzzleDir))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("store: list puzzles: %w", err)
	}
	return entries, nil
}

// IDs returns the id of every puzzle record on disk without opening one. A
// deleted finished puzzle is still a file, so its id stays in the list even
// though List and Load hide it — the code it wears is deliberately not freed
// for reuse (see takenCodes in internal/ui).
func (s *JSON) IDs() ([]string, error) {
	entries, err := s.readDir()
	if err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(entries))
	for _, e := range entries {
		if id, ok := puzzleIDFromName(e); ok {
			ids = append(ids, id)
		}
	}
	// The listing is sorted by name already, but the contract is the id order
	// rather than whatever the filesystem hands back.
	sort.Strings(ids)
	return ids, nil
}

// Exists reports whether id names a puzzle record on disk, matching
// HasID(IDs(), id) without listing the directory. Lstat, not Stat: IDs decides
// by the directory entry's own type, so a symlink (even a dangling one) is a
// record name there and a directory is not — Stat would follow the link and
// disagree.
func (s *JSON) Exists(id string) (bool, error) {
	if !game.ValidID(id) {
		return false, nil
	}
	info, err := os.Lstat(filepath.Join(s.dir, puzzleDir, id+".json"))
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("store: look up puzzle %s: %w", id, err)
	}
	return !info.IsDir(), nil
}

// All returns every readable record, tombstones included — stats need them to
// see where a deleted puzzle broke a streak, and they are the one caller that
// does. Unreadable files are skipped rather than failing the whole call, so one
// bad save cannot lock the player out of their history.
func (s *JSON) All() ([]*game.Game, error) {
	entries, err := s.readDir()
	if err != nil {
		return nil, err
	}

	type rec struct {
		path, id string
		regular  bool
	}
	recs := make([]rec, 0, len(entries))
	for _, e := range entries {
		id, ok := puzzleIDFromName(e)
		if !ok {
			continue
		}
		recs = append(recs, rec{
			path:    filepath.Join(s.dir, puzzleDir, id+".json"),
			id:      id,
			regular: e.Type().IsRegular(),
		})
	}
	games := make([]*game.Game, 0, len(recs))
	if len(recs) < 64 || runtime.GOMAXPROCS(0) <= 1 {
		for _, r := range recs {
			g, err := s.loadFile(r.path, r.id, r.regular)
			if err != nil {
				continue
			}
			games = append(games, g)
		}
		return games, nil
	}
	results := make([]*game.Game, len(recs))
	workers := min(runtime.GOMAXPROCS(0), len(recs), 8)
	var next atomic.Int64
	var wg sync.WaitGroup
	wg.Add(workers)
	for range workers {
		go func() {
			defer wg.Done()
			for {
				i := int(next.Add(1) - 1)
				if i >= len(recs) {
					return
				}
				r := recs[i]
				if g, err := s.loadFile(r.path, r.id, r.regular); err == nil {
					results[i] = g
				}
			}
		}()
	}
	wg.Wait()
	for _, g := range results {
		if g != nil {
			games = append(games, g)
		}
	}
	return games, nil
}

func (s *JSON) List() ([]Summary, error) {
	games, err := s.All()
	if err != nil {
		return nil, err
	}
	return Summaries(games), nil
}

// writeFileAtomic writes via a temp file in the same directory, then renames.
// Same-directory matters: rename is only atomic within a filesystem.
//
// There is deliberately no fsync. The promise a save keeps is the one the game
// screen states — a kill -9 costs nothing — and the rename alone keeps it: once
// it returns, every later read sees the whole new file, whatever happens to the
// process. A sync buys only the stronger promise, that a save also survives a
// power cut or an OS crash. It cost about 4.5 ms per guess on ext4, more on
// macOS, where Go's Sync is F_FULLFSYNC, and about 45 s of a 10,000-record
// restore, and it never kept that stronger promise: the directory was not
// synced after the rename, so a new puzzle's file could still be lost. Keeping
// it properly needs the directory sync and a writer goroutine, so the UI does
// not wait on two syncs per guess. That was weighed on 2026-10-03 and not
// chosen. docs/UPGRADING.md ("What a save survives") is the player's copy of
// this decision; change both together.
func writeFileAtomic(path string, b []byte) error {
	dir := filepath.Dir(path)
	f, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return fmt.Errorf("store: create temp in %s: %w", dir, err)
	}
	tmp := f.Name()
	cleanup := true
	defer func() {
		if cleanup {
			os.Remove(tmp)
		}
	}()

	if _, err := f.Write(b); err != nil {
		f.Close()
		return fmt.Errorf("store: write %s: %w", tmp, err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("store: close %s: %w", tmp, err)
	}
	if err := os.Rename(tmp, path); err != nil {
		return fmt.Errorf("store: rename into %s: %w", path, err)
	}
	cleanup = false
	return nil
}
