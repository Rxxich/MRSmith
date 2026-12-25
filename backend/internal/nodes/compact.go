package nodes

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io/fs"
	"os"
	"runtime"
	"sync"
	"time"

	bolt "go.etcd.io/bbolt"
)

const (
	// histFill: points come in the order of time, so pages may be filled
	// almost whole instead of being split in the middle.
	histFill = 0.9
	// histFormat 2: points are packed, see pack.go.
	histFormat = 2
	histBatch  = 4000
)

// histLoose: a file with more free pages than used ones is written anew when
// it is at least this big. Tests make it smaller.
var histLoose int64 = 64 << 20

var (
	histMeta      = []byte("meta")
	histFormatKey = []byte("format")
)

// needsRewrite tells a file of an older panel, or one that is mostly holes:
// bbolt never gives space back.
func needsRewrite(db *bolt.DB) bool {
	old, loose := false, false
	_ = db.View(func(tx *bolt.Tx) error {
		b := tx.Bucket(histBucket)
		if b == nil {
			return nil
		}
		if k, _ := b.Cursor().First(); k == nil {
			return nil
		}
		m := tx.Bucket(histMeta)
		old = m == nil || !bytes.Equal(m.Get(histFormatKey), []byte{histFormat})
		return nil
	})
	if st := db.Stats(); !old {
		_ = db.View(func(tx *bolt.Tx) error {
			free := int64(st.FreePageN+st.PendingPageN) * int64(db.Info().PageSize)
			loose = tx.Size() >= histLoose && free > tx.Size()/2
			return nil
		})
	}
	return old || loose
}

type histRec struct{ k, v []byte }

// rewriteHistory copies the points that are still kept into a new file with
// full pages and puts it in place of the old one. On any error the old file
// stays as it was: both kinds of points are readable.
func rewriteHistory(path string, now time.Time, known func(node string) bool) (err error) {
	tmp := path + ".new"
	if err := os.Remove(tmp); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	src, err := bolt.Open(path, 0o600, &bolt.Options{Timeout: 3 * time.Second, ReadOnly: true})
	if err != nil {
		return err
	}
	dst, err := bolt.Open(tmp, 0o600, &bolt.Options{Timeout: 3 * time.Second, NoSync: true})
	if err != nil {
		src.Close()
		return err
	}
	done := false
	defer func() {
		if !done {
			src.Close()
			dst.Close()
			os.Remove(tmp)
		}
	}()
	if err := dst.Update(func(tx *bolt.Tx) error {
		if _, err := tx.CreateBucketIfNotExists(histBucket); err != nil {
			return err
		}
		return markFormat(tx)
	}); err != nil {
		return err
	}
	put := func(batch []histRec) error {
		if err := packAll(batch); err != nil {
			return err
		}
		return dst.Update(func(tx *bolt.Tx) error {
			b := tx.Bucket(histBucket)
			b.FillPercent = histFill
			for _, r := range batch {
				if err := b.Put(r.k, r.v); err != nil {
					return err
				}
			}
			return nil
		})
	}
	err = src.View(func(tx *bolt.Tx) error {
		var batch []histRec
		err := tx.Bucket(histBucket).ForEach(func(k, v []byte) error {
			if !keptPoint(k, now, known) {
				return nil
			}
			batch = append(batch, histRec{bytes.Clone(k), bytes.Clone(v)})
			if len(batch) < histBatch {
				return nil
			}
			err := put(batch)
			batch = batch[:0]
			return err
		})
		if err != nil {
			return err
		}
		return put(batch)
	})
	if err != nil {
		return err
	}
	if err := dst.Sync(); err != nil {
		return err
	}
	if err := dst.Close(); err != nil {
		return err
	}
	if err := src.Close(); err != nil {
		return err
	}
	done = true
	if err := os.Rename(tmp, path); err != nil {
		os.Remove(tmp)
		return err
	}
	return nil
}

func markFormat(tx *bolt.Tx) error {
	m, err := tx.CreateBucketIfNotExists(histMeta)
	if err != nil {
		return err
	}
	return m.Put(histFormatKey, []byte{histFormat})
}

// keptPoint tells whether a key is a point of a node the panel has, not
// older than its level is kept.
func keptPoint(k []byte, now time.Time, known func(string) bool) bool {
	n := len(k) - 10 // "/", the level, eight bytes of time
	if n <= 0 || k[n] != '/' || !known(string(k[:n])) {
		return false
	}
	at := time.Unix(0, int64(binary.BigEndian.Uint64(k[n+2:])))
	for _, t := range levels {
		if t.key == k[n+1] {
			return !at.Before(now.Add(-t.disk))
		}
	}
	return false
}

// packAll squeezes the plain points of a batch on every core.
func packAll(batch []histRec) error {
	workers := min(runtime.GOMAXPROCS(0), 8)
	errs := make([]error, workers)
	var wg sync.WaitGroup
	for w := range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := w; i < len(batch); i += workers {
				if v := batch[i].v; len(v) > 0 && v[0] == '{' {
					if batch[i].v, errs[w] = squeeze(v); errs[w] != nil {
						return
					}
				}
			}
		}()
	}
	wg.Wait()
	return errors.Join(errs...)
}
