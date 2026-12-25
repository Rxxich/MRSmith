// Package backup saves rule sets (with manual edits), the file storage and,
// under a password, the servers into zip archives in a folder next to
// docker-compose.yml, removes old automatic ones, and restores the panel
// from any archive in that folder.
package backup

import (
	"context"
	"errors"
	"fmt"
	"html"
	"io"
	"io/fs"
	"log/slog"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"mrsmith/internal/apperr"
	"mrsmith/internal/rulesets"
	"mrsmith/internal/secret"
	"mrsmith/internal/storage"
	"mrsmith/internal/store"
)

// Telegram delivers archives to the admins.
type Telegram interface {
	// SendFile sends to every admin, or only to chats; left did not get it.
	SendFile(ctx context.Context, path, name, caption string, chats []int64) (left []int64, err error)
	Send(ctx context.Context, html string) error
}

type Options struct {
	Dir       string // the folder with archives, /backup in the container
	PublicURL string // MRSMITH_PUBLIC_URL; wins over the address seen in the browser
	Version   string
	// TelegramMax is the largest archive sent to Telegram.
	TelegramMax int64
	// Box opens the secrets of nodes and certificates; nil leaves them out.
	Box *secret.Box
}

// Settings are what the admin picks in the panel.
type Settings struct {
	EveryHours int  `json:"everyHours"` // 0 is off
	Keep       int  `json:"keep"`       // automatic archives to keep
	Telegram   bool `json:"telegram"`
}

var (
	everyChoices = []int{0, 12, 24, 72, 168}
	keepMin      = 1
	keepMax      = 30
	retryAfter   = 30 * time.Minute
	metaKey      = "backup"
)

// meta is kept in the database, so it survives restarts and is never part
// of an archive.
type meta struct {
	Settings
	// LinkBase is the panel address last seen in the browser, used when
	// MRSMITH_PUBLIC_URL is not set.
	LinkBase   string    `json:"linkBase,omitempty"`
	Server     string    `json:"server"`
	LastAutoAt time.Time `json:"lastAutoAt,omitzero"`
	LastTryAt  time.Time `json:"lastTryAt,omitzero"`
	LastError  string    `json:"lastError,omitempty"`
	// Auto lists automatic archives made here, oldest first. Only these are
	// removed when there are too many.
	Auto []string `json:"auto,omitempty"`
	// Lock is the password of the servers' part; nil: they are left out.
	Lock *lock `json:"lock,omitempty"`
	// Unsent is the last archive while it is on its way to Telegram.
	Unsent *Unsent `json:"unsent,omitempty"`
}

// Unsent is an archive Telegram has not taken.
type Unsent struct {
	File  string `json:"file"`
	Error string `json:"error,omitempty"` // "": the first try is not over
	Tries int    `json:"tries"`
	// NextAt is the next try; zero: there will be none, the file is too big.
	NextAt time.Time `json:"nextAt,omitzero"`
	// Chats are those still without it; nil is all.
	Chats []int64 `json:"chats,omitempty"`
}

// FastTries is how many times the panel tries within the first hour. After
// them it tries every six hours.
const FastTries = 7

func sendPause(tries int) time.Duration {
	switch {
	case tries <= 1:
		return 5 * time.Minute
	case tries < FastTries:
		return 10 * time.Minute
	}
	return 6 * time.Hour
}

// Job is a running or finished operation on archives.
type Job struct {
	Op         string         `json:"op"` // create | restore | send
	Kind       string         `json:"kind,omitempty"`
	Name       string         `json:"name,omitempty"`
	StartedAt  time.Time      `json:"startedAt"`
	FinishedAt time.Time      `json:"finishedAt,omitzero"`
	Error      string         `json:"error,omitempty"`
	Restore    *RestoreResult `json:"restore,omitempty"`
}

type File struct {
	Name     string    `json:"name"`
	Size     int64     `json:"size"`
	ModTime  time.Time `json:"modTime"`
	Auto     bool      `json:"auto"`    // made by the schedule here; old ones are removed
	Foreign  bool      `json:"foreign"` // made by another panel
	Manifest *Manifest `json:"manifest,omitempty"`
	// Opens: the panel has the password of the servers' part.
	Opens bool   `json:"opens,omitempty"`
	Error string `json:"error,omitempty"`
}

type Status struct {
	Dir        string    `json:"dir"`
	Ready      bool      `json:"ready"`
	Problem    string    `json:"problem,omitempty"`
	Settings   Settings  `json:"settings"`
	Telegram   bool      `json:"telegram"`
	LastAutoAt time.Time `json:"lastAutoAt,omitzero"`
	NextAutoAt time.Time `json:"nextAutoAt,omitzero"`
	LastError  string    `json:"lastError,omitempty"`
	Unsent     *Unsent   `json:"unsent,omitempty"`
	Job        *Job      `json:"job"`
	Last       *Job      `json:"last"`
	Files      []File    `json:"files"`
	// Locked is when the password was set: nodes and certificates go into
	// archives since then.
	Locked time.Time `json:"locked,omitzero"`
}

type Service struct {
	opt Options
	db  *store.DB
	rs  *rulesets.Manager
	st  *storage.Service
	tg  Telegram
	log *slog.Logger
	bg  context.Context
	now func() time.Time

	metaMu sync.Mutex
	mu     sync.Mutex
	job    *Job
	last   *Job
	done   chan struct{}  // closed when the running job ends
	wg     sync.WaitGroup // rebuilds after a restore

	onRestored func()
	onServers  func()
}

// OnRestored registers fn to run after a restore swapped the data. Call it
// before Run.
func (s *Service) OnRestored(fn func()) { s.onRestored = fn }

// OnServers registers fn to run after a restore swapped nodes, certificates
// and settings. Call it before Run.
func (s *Service) OnServers(fn func()) { s.onServers = fn }

// New prepares the service. tg may be nil. ctx bounds background work.
func New(ctx context.Context, opt Options, db *store.DB, rs *rulesets.Manager, st *storage.Service, tg Telegram, log *slog.Logger) *Service {
	if opt.TelegramMax == 0 {
		opt.TelegramMax = 50 << 20
	}
	opt.PublicURL = cleanBase(opt.PublicURL)
	return &Service{opt: opt, db: db, rs: rs, st: st, tg: tg, log: log, bg: ctx, now: time.Now}
}

// ---- folder ----------------------------------------------------------------

var (
	errNoFolder = apperr.Bad("Папка для бэкапов не подключена. Добавьте в docker-compose.yml, в volumes панели, строку «- ./backup:/backup» " +
		"(или возьмите docker-compose.yml из репозитория) и выполните docker compose up -d.")
	errNoWrite = apperr.Bad("Панель не может записывать в папку backup: у неё другой владелец. Возьмите docker-compose.yml из репозитория " +
		"(он сам выдаёт права) или выполните на сервере в папке с docker-compose.yml: chown -R 65532:65532 backup")
	errBusy     = apperr.Conflict("с бэкапами уже идёт работа — дождитесь её окончания")
	errBadName  = apperr.Bad("неверное имя файла бэкапа")
	errNotFound = apperr.NotFound("такого файла в папке бэкапов нет — нажмите «Проверить папку»")
)

// folder checks that archives can be written.
func (s *Service) folder() error {
	if s.opt.Dir == "" {
		return errNoFolder
	}
	info, err := os.Stat(s.opt.Dir)
	if err != nil || !info.IsDir() {
		if err == nil || errors.Is(err, fs.ErrNotExist) {
			return errNoFolder
		}
		return apperr.Bad("папка для бэкапов недоступна: %v", err)
	}
	f, err := os.CreateTemp(s.opt.Dir, ".write-test-*")
	if err != nil {
		return errNoWrite
	}
	f.Close()
	os.Remove(f.Name())
	return nil
}

// validName accepts a plain file name ending in .zip: whatever a browser or
// Telegram saved, but nothing that could leave the folder.
func validName(n string) bool {
	if n == "" || len(n) > 200 || !utf8.ValidString(n) || strings.HasPrefix(n, ".") || !strings.HasSuffix(strings.ToLower(n), ".zip") {
		return false
	}
	for _, r := range n {
		if r == '/' || r == '\\' || r == ':' || unicode.IsControl(r) {
			return false
		}
	}
	return true
}

func (s *Service) path(name string) (string, error) {
	if !validName(name) {
		return "", errBadName
	}
	p := filepath.Join(s.opt.Dir, name)
	info, err := os.Stat(p)
	if err != nil || !info.Mode().IsRegular() {
		return "", errNotFound
	}
	return p, nil
}

// ---- settings --------------------------------------------------------------

func (s *Service) meta() meta {
	s.metaMu.Lock()
	defer s.metaMu.Unlock()
	return s.metaLocked()
}

func (s *Service) metaLocked() meta {
	var m meta
	if err := s.db.Get(store.Meta, metaKey, &m); err != nil {
		m = meta{Settings: Settings{Keep: 5}}
	}
	if m.Server == "" {
		m.Server = store.RandomHex(8)
		_ = s.db.Put(store.Meta, metaKey, m)
	}
	if m.Keep < keepMin || m.Keep > keepMax {
		m.Keep = 5
	}
	return m
}

func (s *Service) updateMeta(fn func(m *meta)) meta {
	s.metaMu.Lock()
	defer s.metaMu.Unlock()
	m := s.metaLocked()
	fn(&m)
	if err := s.db.Put(store.Meta, metaKey, m); err != nil {
		s.log.Warn("save backup settings", "err", err)
	}
	return m
}

// SetSettings saves the schedule. linkBase is the panel address the browser
// uses, remembered for automatic archives.
func (s *Service) SetSettings(in Settings, linkBase string) error {
	if !slices.Contains(everyChoices, in.EveryHours) {
		return apperr.Bad("расписание: раз в 12 часов, раз в день, раз в 3 дня, раз в неделю или выключено")
	}
	if in.Keep < keepMin || in.Keep > keepMax {
		return apperr.Bad("хранить автоматических: от %d до %d", keepMin, keepMax)
	}
	if in.Telegram && s.tg == nil {
		return apperr.Bad("Telegram не настроен: задайте TELEGRAM_TOKEN и ADMIN_ID в .env и перезапустите панель")
	}
	s.updateMeta(func(m *meta) {
		if m.EveryHours != in.EveryHours {
			m.LastError, m.LastTryAt = "", time.Time{}
		}
		m.Settings = in
		if !in.Telegram {
			m.Unsent = nil
		}
		if b := cleanBase(linkBase); b != "" {
			m.LinkBase = b
		}
		m.Auto = s.rotate(m.Auto, m.Keep)
	})
	return nil
}

// cleanBase turns an address into scheme://host[/path] or "".
func cleanBase(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil {
		return ""
	}
	return u.Scheme + "://" + strings.ToLower(u.Host) + strings.TrimRight(u.EscapedPath(), "/")
}

func (s *Service) linkBase(fromBrowser string, m meta) string {
	if s.opt.PublicURL != "" {
		return s.opt.PublicURL
	}
	if b := cleanBase(fromBrowser); b != "" {
		return b
	}
	return m.LinkBase
}

// ---- status ----------------------------------------------------------------

func (s *Service) Status() Status {
	m := s.meta()
	st := Status{Dir: s.opt.Dir, Settings: m.Settings, Telegram: s.tg != nil, LastAutoAt: m.LastAutoAt, LastError: m.LastError, Files: []File{}}
	if err := s.folder(); err != nil {
		st.Problem = err.Error()
	} else {
		st.Ready = true
	}
	if m.Unsent != nil && m.Unsent.Error != "" && s.tg != nil {
		u := *m.Unsent
		u.Chats = nil
		st.Unsent = &u
	}
	if m.Lock != nil {
		st.Locked = m.Lock.SetAt
	}
	if m.EveryHours > 0 {
		st.NextAutoAt = nextAuto(m, s.now())
	}
	s.mu.Lock()
	if s.job != nil {
		j := *s.job
		st.Job = &j
	}
	if s.last != nil {
		j := *s.last
		st.Last = &j
	}
	s.mu.Unlock()
	if st.Ready || s.opt.Dir != "" {
		st.Files = s.files(m)
	}
	return st
}

// nextAuto is when the next automatic archive is due; now if it already is.
// The caller passes one "now" for both this and the comparison: two calls
// to the clock would always put "now" a moment before "due".
func nextAuto(m meta, now time.Time) time.Time {
	if m.LastAutoAt.IsZero() {
		next := now
		if m.LastError != "" {
			next = m.LastTryAt.Add(retryAfter)
		}
		return next.UTC()
	}
	next := m.LastAutoAt.Add(time.Duration(m.EveryHours) * time.Hour)
	if m.LastError != "" && m.LastTryAt.After(m.LastAutoAt) {
		next = m.LastTryAt.Add(retryAfter)
	}
	return next.UTC()
}

func (s *Service) files(m meta) []File {
	out := []File{}
	entries, err := os.ReadDir(s.opt.Dir)
	if err != nil {
		return out
	}
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !validName(name) {
			continue
		}
		info, err := e.Info()
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		f := File{Name: name, Size: info.Size(), ModTime: info.ModTime().UTC(), Auto: slices.Contains(m.Auto, name)}
		if man, err := readManifest(filepath.Join(s.opt.Dir, name)); err != nil {
			f.Error = err.Error()
		} else {
			f.Manifest = man
			f.Foreign = man.Server != m.Server
			f.Opens = m.Lock.knows(man.Locked)
		}
		out = append(out, f)
	}
	sort.Slice(out, func(i, j int) bool { return fileTime(out[i]).After(fileTime(out[j])) })
	return out
}

func fileTime(f File) time.Time {
	if f.Manifest != nil {
		return f.Manifest.CreatedAt
	}
	return f.ModTime
}

// ---- jobs ------------------------------------------------------------------

// start runs fn in the background unless another job is running. fn fills
// its own outcome; j, which Status reads, changes only under the lock.
func (s *Service) start(j *Job, fn func(out *Job) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.job != nil {
		return errBusy
	}
	j.StartedAt = s.now().UTC()
	s.job = j
	done := make(chan struct{})
	s.done = done
	go func() {
		defer close(done)
		out := &Job{}
		err := fn(out)
		s.mu.Lock()
		defer s.mu.Unlock()
		if out.Name != "" {
			j.Name = out.Name
		}
		j.Restore = out.Restore
		j.FinishedAt = s.now().UTC()
		if err != nil {
			j.Error = err.Error()
		}
		s.job = nil
		if j.Op != "send" { // its outcome is in Unsent
			s.last = j
		}
	}()
	return nil
}

// Wait blocks until the running job, if any, and the rebuilds it started
// end. Tests use it.
func (s *Service) Wait() {
	s.mu.Lock()
	done := s.done
	s.mu.Unlock()
	if done != nil {
		<-done
	}
	s.wg.Wait()
}

// Dismiss forgets the result of the last finished job, so the panel stops
// showing it.
func (s *Service) Dismiss() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.last = nil
}

// Create starts a backup made by hand.
func (s *Service) Create(linkBase string) error {
	if err := s.folder(); err != nil {
		return err
	}
	if b := cleanBase(linkBase); b != "" {
		s.updateMeta(func(m *meta) { m.LinkBase = b })
	}
	return s.start(&Job{Op: "create", Kind: KindManual}, func(j *Job) error { return s.runCreate(j, KindManual, linkBase) })
}

func (s *Service) runCreate(j *Job, kind, linkBase string) error {
	name, man, err := s.create(kind, linkBase)
	if kind == KindAuto {
		s.updateMeta(func(m *meta) {
			m.LastTryAt = s.now().UTC()
			if err != nil {
				m.LastError = "Автоматический бэкап не создан: " + err.Error()
				return
			}
			m.LastAutoAt, m.LastError = m.LastTryAt, ""
			m.Auto = s.rotate(append(m.Auto, name), m.Keep)
		})
	}
	if err != nil {
		return err
	}
	j.Name = name
	if m := s.meta(); m.Telegram && s.tg != nil {
		s.deliver(Unsent{File: name}, man)
	}
	return nil
}

// Servers asks a restore for the locked part too.
type Servers struct {
	Want bool
	// Password is not needed when the panel has it, see File.Opens.
	Password string
}

// Restore starts replacing the panel's data with an archive. A wrong
// password is an error at once.
func (s *Service) Restore(name, linkBase string, servers Servers) error {
	p, err := s.path(name)
	if err != nil {
		return err
	}
	man, err := readManifest(p)
	if err != nil {
		return apperr.Bad("%s", err.Error())
	}
	if man.Format > formatVersion {
		return apperr.Bad("бэкап сделан более новой версией панели (%s) — обновите панель и попробуйте снова", man.Version)
	}
	if servers.Want {
		if err := s.tryPassword(p, servers.Password); err != nil {
			return err
		}
	}
	return s.start(&Job{Op: "restore", Name: name}, func(j *Job) error {
		res, err := s.restore(s.bg, name, linkBase, servers)
		j.Restore = res
		return err
	})
}

// rotate removes the oldest automatic archives beyond keep, and forgets
// names whose files are gone.
func (s *Service) rotate(names []string, keep int) []string {
	var left []string
	for _, n := range names {
		if _, err := os.Lstat(filepath.Join(s.opt.Dir, n)); err == nil && validName(n) {
			left = append(left, n)
		}
	}
	for len(left) > keep {
		if err := os.Remove(filepath.Join(s.opt.Dir, left[0])); err != nil && !errors.Is(err, fs.ErrNotExist) {
			s.log.Warn("remove old backup", "file", left[0], "err", err)
		} else {
			s.log.Info("old backup removed", "file", left[0])
		}
		left = left[1:]
	}
	return left
}

// ---- files -----------------------------------------------------------------

func (s *Service) busyWith(name string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.job != nil && s.job.Name == name
}

// Open returns an archive for download.
func (s *Service) Open(name string) (*os.File, error) {
	p, err := s.path(name)
	if err != nil {
		return nil, err
	}
	f, err := os.Open(p)
	if err != nil {
		return nil, apperr.Bad("%s", notZip(err).Error())
	}
	return f, nil
}

func (s *Service) Delete(name string) error {
	p, err := s.path(name)
	if err != nil {
		return err
	}
	if s.busyWith(name) {
		return errBusy
	}
	if err := os.Remove(p); err != nil {
		return apperr.Bad("не удалось удалить файл: %v", err)
	}
	s.updateMeta(func(m *meta) {
		m.Auto = slices.DeleteFunc(m.Auto, func(n string) bool { return n == name })
		if m.Unsent != nil && m.Unsent.File == name {
			m.Unsent = nil
		}
	})
	return nil
}

// Save puts an uploaded archive into the folder, keeping its name unless it
// is taken. Anything that is not an MRSmith backup is refused.
func (s *Service) Save(name string, r io.Reader, limit int64) (*File, error) {
	if err := s.folder(); err != nil {
		return nil, err
	}
	name = filepath.Base(strings.ReplaceAll(name, "\\", "/"))
	if !validName(name) {
		return nil, apperr.Bad("нужен файл бэкапа .zip")
	}
	tmp, err := os.CreateTemp(s.opt.Dir, ".upload-*.tmp")
	if err != nil {
		return nil, errNoWrite
	}
	ok := false
	defer func() {
		if !ok {
			tmp.Close()
			os.Remove(tmp.Name())
		}
	}()
	n, err := io.Copy(tmp, io.LimitReader(r, limit+1))
	if err != nil {
		return nil, err
	}
	if n > limit {
		return nil, apperr.TooLarge(fmt.Sprintf("файл больше %d МБ — положите его в папку backup на сервере и нажмите «Проверить папку»", limit>>20))
	}
	if err := tmp.Close(); err != nil {
		return nil, err
	}
	man, err := readManifest(tmp.Name())
	if err != nil {
		return nil, apperr.Bad("%s", err.Error())
	}
	final := name
	base := strings.TrimSuffix(name, filepath.Ext(name))
	for i := 2; ; i++ {
		if _, err := os.Lstat(filepath.Join(s.opt.Dir, final)); errors.Is(err, fs.ErrNotExist) {
			break
		}
		final = fmt.Sprintf("%s-%d.zip", base, i)
	}
	if err := os.Rename(tmp.Name(), filepath.Join(s.opt.Dir, final)); err != nil {
		return nil, err
	}
	ok = true
	m := s.meta()
	return &File{Name: final, Size: n, ModTime: s.now().UTC(), Manifest: man, Foreign: man.Server != m.Server}, nil
}

// ---- schedule --------------------------------------------------------------

// Run makes automatic archives on schedule until ctx ends.
func (s *Service) Run(ctx context.Context) {
	s.adoptUnsent()
	t := time.NewTicker(time.Minute)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s.tick()
		}
	}
}

func (s *Service) tick() {
	m := s.meta()
	now := s.now()
	if m.EveryHours > 0 && !now.Before(nextAuto(m, now)) {
		_ = s.start(&Job{Op: "create", Kind: KindAuto}, func(j *Job) error { return s.runCreate(j, KindAuto, "") })
		return
	}
	if u := m.Unsent; u != nil && !u.NextAt.IsZero() && !now.Before(u.NextAt) {
		_ = s.Resend()
	}
}

// ---- telegram --------------------------------------------------------------

// sentLater is how 1.2.0 noted an automatic archive that was not sent.
const sentLater = "Бэкап создан, но в Telegram не отправлен: "

// adoptUnsent takes such an archive over, so that it still goes out.
func (s *Service) adoptUnsent() {
	m := s.meta()
	why, ok := strings.CutPrefix(m.LastError, sentLater)
	if !ok {
		return
	}
	s.updateMeta(func(m *meta) {
		m.LastError = ""
		if n := len(m.Auto); n > 0 && m.Telegram && m.Unsent == nil {
			m.Unsent = &Unsent{File: m.Auto[n-1], Error: why, Tries: 1, NextAt: s.now().UTC()}
		}
	})
}

// Resend tries the archive Telegram has not taken once more.
func (s *Service) Resend() error {
	m := s.meta()
	if m.Unsent == nil {
		return apperr.NotFound("неотправленных бэкапов нет")
	}
	if s.tg == nil {
		return apperr.Bad("Telegram не настроен: задайте TELEGRAM_TOKEN и ADMIN_ID в .env и перезапустите панель")
	}
	u := *m.Unsent
	p, err := s.path(u.File)
	var man *Manifest
	if err == nil {
		man, err = readManifest(p)
	}
	if err != nil { // removed by hand: nothing to send
		s.updateMeta(func(m *meta) { m.Unsent = nil })
		return errNotFound
	}
	return s.start(&Job{Op: "send", Name: u.File}, func(*Job) error {
		s.deliver(u, man)
		return nil
	})
}

// DropUnsent gives up on sending: the archive stays on the server only.
func (s *Service) DropUnsent() error {
	s.mu.Lock()
	busy := s.job != nil
	s.mu.Unlock()
	if busy {
		return errBusy
	}
	s.updateMeta(func(m *meta) { m.Unsent = nil })
	return nil
}

// deliver sends an archive and notes when to try again. A newer archive
// takes the place of an older one that did not go out.
func (s *Service) deliver(u Unsent, man *Manifest) {
	// Written down first: a restart in the middle must not lose it.
	u.NextAt = s.now().Add(sendPause(1)).UTC()
	s.updateMeta(func(m *meta) { c := u; m.Unsent = &c })
	left, err := s.sendTelegram(u.File, man, u.Chats)
	if err == nil {
		s.updateMeta(func(m *meta) { m.Unsent = nil })
		return
	}
	if s.bg.Err() != nil {
		return
	}
	s.log.Warn("backup to telegram", "file", u.File, "err", err)
	u.Tries++
	u.Error, u.Chats, u.NextAt = err.Error(), left, time.Time{}
	if !errors.Is(err, errTooBig) {
		wait := sendPause(u.Tries)
		var busy interface{ RetryAfter() time.Duration }
		if errors.As(err, &busy) {
			wait = max(wait, busy.RetryAfter())
		}
		u.NextAt = s.now().Add(wait).UTC()
	}
	s.updateMeta(func(m *meta) { m.Unsent = &u })
}

var errTooBig = errors.New("файл слишком большой")

func (s *Service) sendTelegram(name string, man *Manifest, chats []int64) ([]int64, error) {
	ctx, cancel := context.WithTimeout(s.bg, 20*time.Minute)
	defer cancel()
	p := filepath.Join(s.opt.Dir, name)
	info, err := os.Stat(p)
	if err != nil {
		return chats, err
	}
	what := summary(man)
	if info.Size() > s.opt.TelegramMax {
		msg := fmt.Sprintf("<b>Бэкап MRSmith</b>\n%s\n\nФайл %s весит %s, а Telegram принимает от ботов файлы до %s: он есть только в папке backup на сервере.",
			html.EscapeString(what), html.EscapeString(name), sizeText(info.Size()), sizeText(s.opt.TelegramMax))
		if err := s.tg.Send(ctx, msg); err != nil {
			return chats, err
		}
		return nil, fmt.Errorf("%w: Telegram принимает от ботов до %s, отправлено только сообщение", errTooBig, sizeText(s.opt.TelegramMax))
	}
	return s.tg.SendFile(ctx, p, name, "<b>Бэкап MRSmith</b>\n"+html.EscapeString(what), chats)
}

func summary(m *Manifest) string {
	return count(m.Rulesets, "набор правил", "набора правил", "наборов правил") + ", " +
		count(m.Objects, "файл", "файла", "файлов") + " в хранилище"
}

func count(n int, one, few, many string) string {
	form := many
	switch m10, m100 := n%10, n%100; {
	case m10 == 1 && m100 != 11:
		form = one
	case m10 >= 2 && m10 <= 4 && (m100 < 12 || m100 > 14):
		form = few
	}
	return fmt.Sprintf("%d %s", n, form)
}

func sizeText(n int64) string {
	switch {
	case n >= 1<<30:
		return strings.Replace(fmt.Sprintf("%.1f ГБ", float64(n)/(1<<30)), ".", ",", 1)
	case n >= 1<<20:
		return strings.Replace(fmt.Sprintf("%.1f МБ", float64(n)/(1<<20)), ".", ",", 1)
	case n >= 1<<10:
		return fmt.Sprintf("%d КБ", n>>10)
	}
	return fmt.Sprintf("%d Б", n)
}
