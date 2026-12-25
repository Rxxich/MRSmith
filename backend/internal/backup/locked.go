package backup

import (
	"archive/zip"
	"bytes"
	"compress/flate"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"time"

	"mrsmith/internal/apperr"
	"mrsmith/internal/secret"
	"mrsmith/internal/store"
)

// The servers live in a part of the archive of their own, locked with a
// password: nodes, their settings, certificates with keys, DNS accounts,
// the protection profile and the settings of the panel. Without a password
// they are left out: an archive goes to Telegram and to other disks.
//
// Secrets are sealed with the key of this panel, which never leaves it, so
// they are opened for the archive and sealed again by the panel that
// restores them.
const (
	lockedName  = "servers.enc"
	lockedV     = 1
	lockedLabel = "mrsmith-backup/servers"
	keyLabel    = "backup/key"
	maxLocked   = 64 << 20
	saltLen     = 16
	minPassword = 10
	maxPassword = 256
)

// Locked says in the manifest what the locked part holds.
type Locked struct {
	V     int    `json:"v"`
	Salt  string `json:"salt"`
	Nodes int    `json:"nodes"`
	Certs int    `json:"certs"`
	DNS   int    `json:"dns"`
}

// lock is the password as the panel keeps it: the key made of it, sealed.
type lock struct {
	Salt  string    `json:"salt"`
	Key   string    `json:"key"`
	SetAt time.Time `json:"setAt"`
}

type lockedRecord struct {
	Key string          `json:"key"`
	Raw json.RawMessage `json:"raw"`
}

// lockedDump is what is inside: records by table.
type lockedDump map[string][]lockedRecord

var (
	lockedTables = [][]byte{store.Nodes, store.Secrets, store.DNSAccounts, store.Certs}
	// lockedMeta are the records of the common table that go along.
	lockedMeta = []string{"guard-settings", "guard-lists", "prefs"}

	errNeedPassword  = apperr.Bad("ноды и сертификаты в этом бэкапе под паролем, введите его")
	errWrongPassword = apperr.Bad("пароль не подходит к этому бэкапу")
	errNoLocked      = apperr.Bad("в этом бэкапе нет нод и сертификатов")
)

// sealed are the fields that hold secrets, by table, and the label each is
// bound to.
var sealed = map[string]struct {
	fields [][]string
	label  string
}{
	string(store.Secrets):     {[][]string{{"secretKey"}, {"key"}}, "secrets/"},
	string(store.DNSAccounts): {[][]string{{"creds"}}, "dns/"},
	string(store.Certs):       {[][]string{{"issued", "key"}}, "cert/"},
}

// SetPassword sets the password of the servers' part, or with an empty one
// leaves them out of new archives. Old archives keep their own.
func (s *Service) SetPassword(password string) error {
	if s.opt.Box == nil {
		return apperr.Bad("в этой сборке ноды в бэкап не входят")
	}
	if password == "" {
		s.updateMeta(func(m *meta) { m.Lock = nil })
		return nil
	}
	if n := len([]rune(password)); n < minPassword || n > maxPassword {
		return apperr.Bad("пароль бэкапа: от %d до %d символов", minPassword, maxPassword)
	}
	salt := make([]byte, saltLen)
	if _, err := rand.Read(salt); err != nil {
		return err
	}
	s.keepKey(salt, secret.PasswordKey(password, salt))
	return nil
}

func (s *Service) keepKey(salt, key []byte) {
	l := &lock{Salt: base64.RawStdEncoding.EncodeToString(salt), Key: s.opt.Box.Seal(key, keyLabel), SetAt: s.now().UTC()}
	s.updateMeta(func(m *meta) { m.Lock = l })
}

// each calls fn for every sealed field of a record and returns the record
// with what fn made of it.
func eachSealed(table string, r lockedRecord, fn func(value, label string) string) (lockedRecord, error) {
	spec, ok := sealed[table]
	if !ok {
		return r, nil
	}
	var top map[string]json.RawMessage
	if err := json.Unmarshal(r.Raw, &top); err != nil {
		return r, err
	}
	for _, path := range spec.fields {
		in := top
		if len(path) == 2 { // one level down
			if top[path[0]] == nil || string(top[path[0]]) == "null" {
				continue
			}
			in = nil
			if err := json.Unmarshal(top[path[0]], &in); err != nil {
				return r, err
			}
		}
		last := path[len(path)-1]
		var v string
		if in[last] == nil || json.Unmarshal(in[last], &v) != nil || v == "" {
			continue
		}
		in[last], _ = json.Marshal(fn(v, spec.label+r.Key))
		if len(path) == 2 {
			raw, err := json.Marshal(in)
			if err != nil {
				return r, err
			}
			top[path[0]] = raw
		}
	}
	raw, err := json.Marshal(top)
	return lockedRecord{Key: r.Key, Raw: raw}, err
}

// writeLocked puts the servers' part into an archive. dump holds the
// records as they are in the database.
func (s *Service) writeLocked(zw *zip.Writer, l *lock, dump lockedDump, at time.Time) (*Locked, error) {
	key, err := s.opt.Box.Open(l.Key, keyLabel)
	if err != nil {
		return nil, errors.New("пароль бэкапа не читается, задайте его заново")
	}
	box, err := secret.New(key)
	if err != nil {
		return nil, err
	}
	lost := 0
	for table, recs := range dump {
		for i, r := range recs {
			recs[i], err = eachSealed(table, r, func(v, label string) string {
				plain, err := s.opt.Box.Open(v, label)
				if err != nil {
					lost++ // the panel itself cannot read it either
					return ""
				}
				return base64.RawStdEncoding.EncodeToString(plain)
			})
			if err != nil {
				return nil, fmt.Errorf("запись %s/%s: %w", table, r.Key, err)
			}
		}
	}
	if lost > 0 {
		s.log.Warn("backup: secrets that do not open were left out", "count", lost)
	}
	raw, err := json.Marshal(dump)
	if err != nil {
		return nil, err
	}
	var packed bytes.Buffer
	fw, err := flate.NewWriter(&packed, flate.BestCompression)
	if err != nil {
		return nil, err
	}
	if _, err := fw.Write(raw); err != nil {
		return nil, err
	}
	if err := fw.Close(); err != nil {
		return nil, err
	}
	w, err := zw.CreateHeader(&zip.FileHeader{Name: lockedName, Method: zip.Deflate, Modified: at})
	if err != nil {
		return nil, err
	}
	if _, err := io.WriteString(w, box.Seal(packed.Bytes(), lockedLabel)); err != nil {
		return nil, err
	}
	return &Locked{V: lockedV, Salt: l.Salt, Nodes: len(dump[string(store.Nodes)]), Certs: len(dump[string(store.Certs)]), DNS: len(dump[string(store.DNSAccounts)])}, nil
}

// knows tells whether the panel has the password of an archive.
func (l *lock) knows(in *Locked) bool { return l != nil && in != nil && l.Salt == in.Salt }

// openLocked reads the servers' part with the password, or without one when
// the panel has it. key is what the password gave, nil when it was not used.
func (s *Service) openLocked(files map[string]*zip.File, man *Manifest, password string) (dump lockedDump, salt, key []byte, err error) {
	f := files[lockedName]
	if man.Locked == nil || f == nil || s.opt.Box == nil {
		return nil, nil, nil, errNoLocked
	}
	if man.Locked.V > lockedV {
		return nil, nil, nil, apperr.Bad("бэкап сделан более новой версией панели (%s) — обновите панель и попробуйте снова", man.Version)
	}
	salt, err = base64.RawStdEncoding.DecodeString(man.Locked.Salt)
	if err != nil || len(salt) != saltLen {
		return nil, nil, nil, apperr.Bad("архив повреждён: неверная соль пароля")
	}
	if l := s.meta().Lock; password == "" {
		if !l.knows(man.Locked) {
			return nil, nil, nil, errNeedPassword
		}
		if key, err = s.opt.Box.Open(l.Key, keyLabel); err != nil {
			return nil, nil, nil, errNeedPassword
		}
	} else {
		if len(password) > 4*maxPassword {
			return nil, nil, nil, errWrongPassword
		}
		key = secret.PasswordKey(password, salt)
	}
	if f.UncompressedSize64 > maxLocked {
		return nil, nil, nil, apperr.Bad("слишком большой файл внутри архива")
	}
	rc, err := f.Open()
	if err != nil {
		return nil, nil, nil, err
	}
	defer rc.Close()
	text, err := io.ReadAll(io.LimitReader(rc, maxLocked))
	if err != nil {
		return nil, nil, nil, apperr.Bad("архив повреждён")
	}
	box, err := secret.New(key)
	if err != nil {
		return nil, nil, nil, err
	}
	packed, err := box.Open(string(text), lockedLabel)
	if err != nil {
		return nil, nil, nil, errWrongPassword
	}
	raw, err := io.ReadAll(io.LimitReader(flate.NewReader(bytes.NewReader(packed)), maxJSON))
	if err != nil {
		return nil, nil, nil, apperr.Bad("архив повреждён: ноды не читаются")
	}
	if err := json.Unmarshal(raw, &dump); err != nil {
		return nil, nil, nil, apperr.Bad("архив повреждён: ноды не читаются")
	}
	return dump, salt, key, nil
}

// adopt turns the records of an archive into ones for this panel: secrets
// are sealed with its key, and a node it already has keeps its present
// token, which the agent holds.
func (s *Service) adopt(dump lockedDump) (tables map[string][]store.Record, meta map[string]any, err error) {
	tables, meta = map[string][]store.Record{}, map[string]any{}
	for _, t := range lockedTables {
		name := string(t)
		tables[name] = nil
		seen := map[string]bool{}
		for _, r := range dump[name] {
			if r.Key == "" || len(r.Key) > 200 || seen[r.Key] || !json.Valid(r.Raw) {
				return nil, nil, fmt.Errorf("архив повреждён: запись %s", name)
			}
			seen[r.Key] = true
			bad := false
			r, err := eachSealed(name, r, func(v, label string) string {
				plain, err := base64.RawStdEncoding.DecodeString(v)
				bad = bad || err != nil
				return s.opt.Box.Seal(plain, label)
			})
			if err != nil || bad {
				return nil, nil, fmt.Errorf("архив повреждён: запись %s", name)
			}
			if name == string(store.Nodes) {
				if r.Raw, err = s.keepToken(r); err != nil {
					return nil, nil, err
				}
			}
			tables[name] = append(tables[name], store.Record{Key: r.Key, Raw: r.Raw})
		}
	}
	for _, r := range dump[string(store.Meta)] {
		for _, k := range lockedMeta {
			if r.Key == k && json.Valid(r.Raw) {
				meta[k] = r.Raw
			}
		}
	}
	return tables, meta, nil
}

func (s *Service) keepToken(r lockedRecord) (json.RawMessage, error) {
	var n map[string]json.RawMessage
	if err := json.Unmarshal(r.Raw, &n); err != nil || n["tokenHash"] == nil {
		return nil, errors.New("архив повреждён: запись ноды")
	}
	var have struct {
		TokenHash string `json:"tokenHash"`
	}
	if s.db.Get(store.Nodes, r.Key, &have) == nil && have.TokenHash != "" {
		n["tokenHash"], _ = json.Marshal(have.TokenHash)
	}
	return json.Marshal(n)
}
