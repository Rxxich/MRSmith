package telemetry

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	bolt "go.etcd.io/bbolt"

	"mrsmith/internal/diskfree"
	"mrsmith/internal/nodeproto"
)

// loose: a file with more free pages than used ones is written anew when it
// is at least this big. Tests make it smaller.
var loose int64 = 64 << 20

// compact gives the free pages of the file back to the disk: bbolt never
// does. Whatever goes wrong, the old file stays.
func compact(path string) {
	if fi, err := os.Stat(path); err != nil || fi.Size() < loose {
		return
	}
	src, err := bolt.Open(path, 0o600, &bolt.Options{Timeout: 3 * time.Second, NoFreelistSync: true})
	if err != nil {
		return
	}
	defer src.Close()
	st := src.Stats()
	size, free := int64(0), int64(st.FreePageN+st.PendingPageN)*int64(src.Info().PageSize)
	_ = src.View(func(tx *bolt.Tx) error { size = tx.Size(); return nil })
	if free <= size/2 {
		return
	}
	// The copy needs room beside the old file.
	if room, ok := diskfree.Of(filepath.Dir(path)); ok && room < uint64(size-free)*2+MinFree {
		return
	}
	tmp := path + ".new"
	if err := os.Remove(tmp); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return
	}
	defer os.Remove(tmp) // gone already when all went well
	dst, err := bolt.Open(tmp, 0o600, &bolt.Options{Timeout: 3 * time.Second, NoFreelistSync: true, NoSync: true})
	if err != nil {
		return
	}
	err = bolt.Compact(dst, src, 16<<20)
	if err == nil {
		err = dst.Sync()
	}
	if err = errors.Join(err, dst.Close()); err != nil {
		return
	}
	if src.Close() == nil {
		_ = os.Rename(tmp, path)
	}
}

// packOldBatch is how many windows are packed in one go: whoever writes
// meanwhile waits for it.
const packOldBatch = 20

// PackOld packs the windows an older panel left as JSON, a few at a time so
// that nobody notices. It returns how many there were.
func (s *Store) PackOld(ctx context.Context) (int, error) {
	type rec struct{ day, k, v []byte }
	done := 0
	var at rec // the last one looked at
	for {
		var batch []rec
		err := s.db.View(func(tx *bolt.Tx) error {
			root := tx.Bucket(bXray)
			days := root.Cursor()
			for d, _ := days.Seek(at.day); d != nil; d, _ = days.Next() {
				b := root.Bucket(d)
				if b == nil {
					continue
				}
				c := b.Cursor()
				k, v := c.First()
				if bytes.Equal(d, at.day) {
					if k, v = c.Seek(at.k); bytes.Equal(k, at.k) {
						k, v = c.Next()
					}
				}
				for ; k != nil; k, v = c.Next() {
					if len(v) == 0 || v[0] != '{' {
						continue
					}
					batch = append(batch, rec{bytes.Clone(d), bytes.Clone(k), bytes.Clone(v)})
					if len(batch) == packOldBatch {
						return nil
					}
				}
			}
			return nil
		})
		if err != nil || len(batch) == 0 {
			return done, err
		}
		at = batch[len(batch)-1]
		for i := range batch {
			var w nodeproto.XrayWindow
			if json.Unmarshal(batch[i].v, &w) != nil {
				batch[i].v = nil
				continue
			}
			batch[i].v = packWindow(&w)
		}
		err = s.db.Update(func(tx *bolt.Tx) error {
			for _, r := range batch {
				b := tx.Bucket(bXray).Bucket(r.day)
				// Sent again or dropped meanwhile: leave it alone.
				if b == nil || r.v == nil {
					continue
				}
				if was := b.Get(r.k); len(was) == 0 || was[0] != '{' {
					continue
				}
				if err := b.Put(r.k, r.v); err != nil {
					return err
				}
				done++
			}
			return nil
		})
		if err != nil {
			return done, err
		}
		select {
		case <-ctx.Done():
			return done, ctx.Err()
		case <-time.After(20 * time.Millisecond):
		}
	}
}
