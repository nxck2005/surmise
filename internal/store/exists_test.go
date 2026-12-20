package store

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/nxck2005/surmise/internal/game"
)

// Exists is the per-id form of IDs: it must agree with HasID(IDs(), id) for
// every state a record can be in without opening anything.
func TestJSONExistsMatchesIDs(t *testing.T) {
	t.Run("missing", func(t *testing.T) {
		s := newStore(t)
		const id = "8e1c4a72-9b3d-4f60-8123-456789abcde0"
		ok, err := s.Exists(id)
		if err != nil || ok {
			t.Errorf("Exists(missing) = %v, %v; want false, nil", ok, err)
		}
	})

	t.Run("active", func(t *testing.T) {
		s := newStore(t)
		g := newGame(t, 5)
		if err := s.Save(g); err != nil {
			t.Fatal(err)
		}
		if ok, err := s.Exists(g.ID); err != nil || !ok {
			t.Errorf("Exists(active) = %v, %v; want true, nil", ok, err)
		}
	})

	t.Run("tombstone", func(t *testing.T) {
		s := newStore(t)
		g := wonGame(t)
		if err := s.Save(g); err != nil {
			t.Fatal(err)
		}
		if err := s.Delete(g.ID); err != nil {
			t.Fatal(err)
		}
		if ok, err := s.Exists(g.ID); err != nil || !ok {
			t.Errorf("Exists(tombstone) = %v, %v; want true, nil", ok, err)
		}
		if _, err := s.Load(g.ID); !errors.Is(err, ErrNotFound) {
			t.Errorf("Load(tombstone) = %v, want ErrNotFound", err)
		}
	})

	t.Run("corrupt", func(t *testing.T) {
		s := newStore(t)
		g := newGame(t, 5)
		path := filepath.Join(s.dir, puzzleDir, g.ID+".json")
		if err := os.WriteFile(path, []byte("{not json"), 0o600); err != nil {
			t.Fatal(err)
		}
		if ok, err := s.Exists(g.ID); err != nil || !ok {
			t.Errorf("Exists(corrupt) = %v, %v; want true, nil", ok, err)
		}
	})

	t.Run("directory", func(t *testing.T) {
		s := newStore(t)
		g := newGame(t, 5)
		if err := os.MkdirAll(mustPath(t, s, g.ID), 0o700); err != nil {
			t.Fatal(err)
		}
		if ok, err := s.Exists(g.ID); err != nil || ok {
			t.Errorf("Exists(directory) = %v, %v; want false, nil", ok, err)
		}
		if ids, err := s.IDs(); err != nil || HasID(ids, g.ID) {
			t.Errorf("IDs includes directory: %v, %v", ids, err)
		}
	})

	t.Run("dangling symlink", func(t *testing.T) {
		s := newStore(t)
		g := newGame(t, 5)
		path := mustPath(t, s, g.ID)
		if err := os.Symlink(filepath.Join(s.dir, "no-such-target"), path); err != nil {
			t.Skipf("symlink unsupported: %v", err)
		}
		// IDs takes a symlink's directory entry as a record name; Exists must
		// answer the same way even though the target does not exist.
		ok, err := s.Exists(g.ID)
		if err != nil || !ok {
			t.Errorf("Exists(dangling symlink) = %v, %v; want true, nil", ok, err)
		}
		ids, err := s.IDs()
		if err != nil {
			t.Fatal(err)
		}
		if !HasID(ids, g.ID) {
			t.Errorf("IDs = %v, want the symlink name %s", ids, g.ID)
		}
	})

	t.Run("invalid ids", func(t *testing.T) {
		s := newStore(t)
		for _, id := range []string{
			"", "../settings", "crane",
			"3F2A7B4C-5D6E-4F70-8123-456789ABCDEF",
		} {
			ok, err := s.Exists(id)
			if err != nil || ok {
				t.Errorf("Exists(%q) = %v, %v; want false, nil", id, ok, err)
			}
		}
	})
}

func TestKVExistsMatchesIDs(t *testing.T) {
	t.Run("missing", func(t *testing.T) {
		s := NewKV(NewMemoryKV())
		const id = "8e1c4a72-9b3d-4f60-8123-456789abcde0"
		if ok, err := s.Exists(id); err != nil || ok {
			t.Errorf("Exists(missing) = %v, %v; want false, nil", ok, err)
		}
	})

	t.Run("active and tombstone", func(t *testing.T) {
		s := NewKV(NewMemoryKV())
		open := newGame(t, 5)
		done := wonGame(t)
		for _, g := range []*game.Game{open, done} {
			if err := s.Save(g); err != nil {
				t.Fatal(err)
			}
		}
		if ok, err := s.Exists(open.ID); err != nil || !ok {
			t.Errorf("Exists(active) = %v, %v; want true, nil", ok, err)
		}
		if err := s.Delete(done.ID); err != nil {
			t.Fatal(err)
		}
		if ok, err := s.Exists(done.ID); err != nil || !ok {
			t.Errorf("Exists(tombstone) = %v, %v; want true, nil", ok, err)
		}
		if err := s.Delete(open.ID); err != nil {
			t.Fatal(err)
		}
		if ok, err := s.Exists(open.ID); err != nil || ok {
			t.Errorf("Exists(deleted unfinished) = %v, %v; want false, nil", ok, err)
		}
	})

	t.Run("corrupt and invalid", func(t *testing.T) {
		kv := NewMemoryKV()
		s := NewKV(kv)
		g := newGame(t, 5)
		if err := kv.Set(kvPuzzleKey(g.ID), "{not json"); err != nil {
			t.Fatal(err)
		}
		if ok, err := s.Exists(g.ID); err != nil || !ok {
			t.Errorf("Exists(corrupt) = %v, %v; want true, nil", ok, err)
		}
		for _, id := range []string{"", "../settings", "crane", "8E1C4A72-9B3D-4F60"} {
			if ok, err := s.Exists(id); err != nil || ok {
				t.Errorf("Exists(%q) = %v, %v; want false, nil", id, ok, err)
			}
		}
	})
}

// A store that does not offer Exists still answers through IDs.
type idsOnlyStore struct{ Store }

func TestRecordExistsFallsBackToIDs(t *testing.T) {
	js := newStore(t)
	g := newGame(t, 5)
	if err := js.Save(g); err != nil {
		t.Fatal(err)
	}
	s := idsOnlyStore{js}
	if _, ok := any(s).(Existser); ok {
		t.Fatal("test wrapper unexpectedly offers Exists")
	}
	if ok, err := RecordExists(s, g.ID); err != nil || !ok {
		t.Errorf("RecordExists(active) = %v, %v; want true, nil", ok, err)
	}
	if ok, err := RecordExists(s, "8e1c4a72-9b3d-4f60-8123-456789abcde0"); err != nil || ok {
		t.Errorf("RecordExists(missing) = %v, %v; want false, nil", ok, err)
	}
}
