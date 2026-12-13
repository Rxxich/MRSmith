package mirror

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"mrsmith/internal/apperr"
	"mrsmith/internal/fetch"
	"mrsmith/internal/storage"
	"mrsmith/internal/store"
)

const (
	// MaxFile caps one mirrored file; installers of desktop apps reach a
	// few hundred megabytes.
	MaxFile     = 2 << 30
	maxManifest = 1 << 20
	// MaxMirror caps what one mirror keeps on the server, so a manifest that
	// suddenly lists huge or countless files cannot fill the disk.
	MaxMirror = 20 << 30
)

func errMirrorFull(limit int64) error {
	size := fmt.Sprintf("%d ГБ", limit>>30)
	if limit < 1<<30 {
		size = fmt.Sprintf("%d МБ", limit>>20)
	}
	return fmt.Errorf("файлы зеркала заняли бы больше %s: выберите меньше файлов", size)
}

var (
	ErrNotFound = apperr.NotFound("зеркало не найдено")
	errBusy     = apperr.Conflict("зеркало уже обновляется — дождитесь окончания")
	errNoBase   = apperr.Bad("не известен адрес панели для ссылок: откройте панель по её публичному адресу или задайте MRSMITH_PUBLIC_URL")
)

type Service struct {
	db        *store.DB
	st        *storage.Service
	fetch     *fetch.Client
	log       *slog.Logger
	publicURL string
	bg        context.Context
	// API is the GitHub API address, asked for file sizes; tests point it
	// elsewhere.
	API string
	// Tick is how often Run looks for mirrors due for a check.
	Tick time.Duration
	// MaxBytes caps the files of one mirror (MaxMirror; tests lower it).
	MaxBytes int64
	// GitHubToken goes with GitHub API requests (never with downloads):
	// 5000 requests an hour instead of 60.
	GitHubToken string
	// OnEvent, when set, hears about new versions and failures, for the
	// change log. Set it before Run.
	OnEvent func(Event)

	mu      sync.Mutex
	running map[string]*job
	wg      sync.WaitGroup
	// dl lets one mirror download at a time: a big release should not
	// take the server's whole bandwidth twice over.
	dl chan struct{}
}

// Event is a change worth a line in the change log: a new version was
// downloaded, or a check failed after working before.
type Event struct {
	ID, Name, Kind string // Kind: changed | error
	Version        string
	Downloaded     int // files downloaded this time
	Files          int // files on the server now
	Message        string
}

func (s *Service) emit(e Event) {
	if s.OnEvent != nil {
		s.OnEvent(e)
	}
}

type job struct {
	cancel context.CancelFunc
	done   chan struct{}
}

// New prepares the service and its bucket. ctx bounds background syncs.
func New(ctx context.Context, db *store.DB, st *storage.Service, f *fetch.Client, publicURL string, log *slog.Logger) (*Service, error) {
	if err := st.EnsurePublicManagedBucket(storage.MirrorBucket); err != nil {
		return nil, err
	}
	s := &Service{
		db: db, st: st, fetch: f, log: log, publicURL: strings.TrimRight(publicURL, "/"), bg: ctx,
		API: "https://api.github.com", Tick: time.Minute, MaxBytes: MaxMirror,
		running: map[string]*job{}, dl: make(chan struct{}, 1),
	}
	s.dropUnknown()
	return s, nil
}

// dropUnknown removes records of a format this version does not know (test
// builds before the first release of mirrors) together with their files.
func (s *Service) dropUnknown() {
	list, err := store.List[Mirror](s.db, store.Mirrors, "")
	if err != nil {
		return
	}
	for _, m := range list {
		if m.Kind == KindManifest || m.Kind == KindFile || m.Kind == KindRelease {
			continue
		}
		_, _ = s.st.DeleteObjects(storage.MirrorBucket, nil, []string{m.ID + "/"})
		_ = s.db.Delete(store.Mirrors, m.ID)
		s.log.Info("removed a mirror of an old format", "mirror", m.ID)
	}
}

func (s *Service) List() ([]Mirror, error) {
	list, err := store.List[Mirror](s.db, store.Mirrors, "")
	if err != nil {
		return nil, err
	}
	slices.SortFunc(list, func(a, b Mirror) int { return a.CreatedAt.Compare(b.CreatedAt) })
	return list, nil
}

func (s *Service) Get(id string) (*Mirror, error) {
	var m Mirror
	if err := s.db.Get(store.Mirrors, id, &m); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	return &m, nil
}

// Syncing reports whether a mirror is being checked or downloaded.
func (s *Service) Syncing(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.running[id] != nil
}

// Inspect tells what a link is (a manifest, a file or GitHub releases) and
// suggests a name and a free folder, before the mirror is created. pre
// shows the newest release even when it is a pre-release.
func (s *Service) Inspect(ctx context.Context, link string, pre bool) (*Preview, error) {
	link = strings.TrimSpace(link)
	if err := fetch.ValidateURL(link); err != nil {
		return nil, invalid("ссылка: %v", err)
	}
	if _, _, _, ok := ReleaseLink(link); ok {
		p, err := s.inspectRelease(ctx, link, pre)
		if p != nil {
			p.ID = s.freeID(p.ID)
		}
		if err != nil {
			if p != nil {
				return p, apperr.New(502, "%s", err.Error())
			}
			return nil, apperr.New(502, "%s", err.Error())
		}
		return p, nil
	}
	p, _, err := s.inspect(ctx, link)
	if err != nil {
		return nil, apperr.New(502, "%s", err.Error())
	}
	p.ID = s.freeID(p.ID)
	return p, nil
}

// freeID adds -2, -3… to a folder name already taken.
func (s *Service) freeID(id string) string {
	cand := id
	for i := 2; i < 1000; i++ {
		var m Mirror
		if err := s.db.Get(store.Mirrors, cand, &m); errors.Is(err, store.ErrNotFound) {
			return cand
		}
		cand = fmt.Sprintf("%s-%d", strings.TrimRight(id[:min(len(id), 55)], "-._"), i)
	}
	return cand
}

func (s *Service) Create(in Input) (*Mirror, error) {
	if err := in.normalize(); err != nil {
		return nil, err
	}
	if s.db.Count(store.Mirrors) >= maxMirrors {
		return nil, invalid("не больше %d зеркал", maxMirrors)
	}
	now := time.Now().UTC()
	m := &Mirror{CreatedAt: now, State: State{Status: StatusPending}}
	apply(m, in)
	m.UpdatedAt = now
	ok, err := s.db.Insert(store.Mirrors, m.ID, m)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, invalid("папка %q уже занята другим зеркалом", m.ID)
	}
	s.start(m.ID)
	return m, nil
}

func apply(m *Mirror, in Input) {
	m.ID, m.Name, m.Kind, m.URL = in.ID, in.Name, in.Kind, in.URL
	m.All, m.Assets, m.IntervalHours, m.Fields, m.Prerelease = in.All, in.Assets, in.IntervalHours, in.Fields, in.Prerelease
	if in.BaseURL != "" {
		m.BaseURL = in.BaseURL
	}
}

// Update changes the settings and syncs again. The folder stays.
func (s *Service) Update(id string, in Input) (*Mirror, error) {
	in.ID = id
	if err := in.normalize(); err != nil {
		return nil, err
	}
	s.stop(id)
	m, err := store.Modify(s.db, store.Mirrors, id, func(m *Mirror) error {
		if m.URL != in.URL || m.Kind != in.Kind {
			// Another link: what was mirrored no longer applies.
			m.State = State{Status: StatusPending}
		}
		apply(m, in)
		m.UpdatedAt = time.Now().UTC()
		return nil
	})
	if errors.Is(err, store.ErrNotFound) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	s.start(id)
	return m, nil
}

// Delete removes the mirror and its files.
func (s *Service) Delete(id string) error {
	if _, err := s.Get(id); err != nil {
		return err
	}
	s.stop(id)
	if _, err := s.st.DeleteObjects(storage.MirrorBucket, nil, []string{id + "/"}); err != nil {
		return err
	}
	return s.db.Delete(store.Mirrors, id)
}

// Sync checks the link now and downloads what changed.
func (s *Service) Sync(id string, baseURL string) error {
	if _, err := s.Get(id); err != nil {
		return err
	}
	if s.Syncing(id) {
		return errBusy
	}
	if baseURL = strings.TrimRight(baseURL, "/"); baseURL != "" && fetch.ValidateURL(baseURL) == nil {
		_, _ = store.Modify(s.db, store.Mirrors, id, func(m *Mirror) error {
			m.BaseURL = baseURL
			return nil
		})
	}
	s.start(id)
	return nil
}

// Reset forgets what was mirrored and downloads it again. A restore from a
// backup calls it: backups keep the mirrors' settings, not their files.
func (s *Service) Reset() {
	if err := s.st.EnsurePublicManagedBucket(storage.MirrorBucket); err != nil {
		s.log.Error("mirror bucket", "err", err)
	}
	s.dropUnknown()
	list, err := s.List()
	if err != nil {
		return
	}
	for _, m := range list {
		s.stop(m.ID)
		_, _ = store.Modify(s.db, store.Mirrors, m.ID, func(m *Mirror) error {
			m.State = State{Status: StatusPending}
			return nil
		})
		s.start(m.ID)
	}
}

// Run checks mirrors on their schedule.
func (s *Service) Run(ctx context.Context) {
	t := time.NewTicker(s.Tick)
	defer t.Stop()
	s.due()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s.due()
		}
	}
}

func (s *Service) due() {
	list, err := s.List()
	if err != nil {
		return
	}
	now := time.Now()
	for _, m := range list {
		pending := m.State.Status == StatusPending
		scheduled := !m.State.NextCheckAt.IsZero() && !now.Before(m.State.NextCheckAt)
		if (pending || scheduled) && !s.Syncing(m.ID) {
			s.start(m.ID)
		}
	}
}

// Wait blocks until background syncs end.
func (s *Service) Wait() { s.wg.Wait() }

func (s *Service) start(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.running[id] != nil {
		return
	}
	ctx, cancel := context.WithCancel(s.bg)
	j := &job{cancel: cancel, done: make(chan struct{})}
	s.running[id] = j
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		defer close(j.done)
		defer cancel()
		err := s.sync(ctx, id)
		s.mu.Lock()
		delete(s.running, id)
		s.mu.Unlock()
		if err != nil && !errors.Is(err, context.Canceled) {
			s.log.Warn("mirror sync failed", "mirror", id, "err", err)
		}
	}()
}

// stop cancels a running sync and waits for it to let go of the files.
func (s *Service) stop(id string) {
	s.mu.Lock()
	j := s.running[id]
	s.mu.Unlock()
	if j == nil {
		return
	}
	j.cancel()
	<-j.done
}

func (s *Service) base(m *Mirror) string {
	if s.publicURL != "" {
		return s.publicURL
	}
	return m.BaseURL
}

// Link is the public address of a file in the mirror bucket.
func Link(base, key string) string {
	parts := strings.Split(key, "/")
	for i, p := range parts {
		parts[i] = url.PathEscape(p)
	}
	return base + "/f/" + storage.MirrorBucket + "/" + strings.Join(parts, "/")
}

func (s *Service) setState(id string, fn func(st *State)) {
	_, _ = store.Modify(s.db, store.Mirrors, id, func(m *Mirror) error {
		fn(&m.State)
		return nil
	})
}

var versionDirBad = regexp.MustCompile(`[^0-9A-Za-z._+-]+`)

// versionDir names the folder of one manifest version.
func versionDir(v string) string {
	d := strings.Trim(versionDirBad.ReplaceAllString(v, "-"), "-.")
	for strings.Contains(d, "..") {
		d = strings.ReplaceAll(d, "..", ".")
	}
	if d == "" {
		return "current"
	}
	if len(d) > 60 {
		d = d[:60]
	}
	return d
}

// sync brings the mirror up to date with its link and records how it went.
func (s *Service) sync(ctx context.Context, id string) (err error) {
	m, err := s.Get(id)
	if err != nil {
		return err
	}
	s.setState(id, func(st *State) {
		st.Status, st.Error, st.Progress = StatusSyncing, "", nil
	})
	defer func() {
		if err == nil {
			return
		}
		msg := err.Error()
		if errors.Is(err, context.Canceled) {
			if s.bg.Err() != nil {
				msg = "панель остановилась во время обновления зеркала"
			} else {
				return // stopped for an edit or a delete, which takes over
			}
		}
		if m.State.Status != StatusError {
			// Once per outage, not on every retry.
			s.emit(Event{ID: m.ID, Name: m.Name, Kind: StatusError, Message: msg})
		}
		now := time.Now().UTC()
		s.setState(id, func(st *State) {
			st.Status, st.Error, st.Progress, st.CheckedAt = StatusError, msg, nil, now
			st.NextCheckAt = time.Time{}
			if m.IntervalHours > 0 {
				// Try again sooner than the full interval.
				st.NextCheckAt = now.Add(min(time.Duration(m.IntervalHours)*time.Hour, time.Hour))
			}
		})
	}()
	switch m.Kind {
	case KindFile:
		return s.syncFile(ctx, m)
	case KindRelease:
		return s.syncRelease(ctx, m)
	}
	return s.syncManifest(ctx, m)
}

func (s *Service) finish(m *Mirror, version string, files []File, downloaded int) {
	var total int64
	n := 0
	for _, f := range files {
		if f.Mirrored {
			total += f.Size
			n++
		}
	}
	if downloaded > 0 {
		s.emit(Event{ID: m.ID, Name: m.Name, Kind: "changed", Version: version, Downloaded: downloaded, Files: n})
	}
	now := time.Now().UTC()
	s.setState(m.ID, func(st *State) {
		*st = State{Status: StatusOK, Version: version, CheckedAt: now, SyncedAt: now, Files: files, Bytes: total}
		if m.IntervalHours > 0 {
			st.NextCheckAt = now.Add(time.Duration(m.IntervalHours) * time.Hour)
		}
	})
}

// syncManifest downloads the picked files the manifest lists, publishes the
// manifest copy, then removes files of older versions. Clients keep getting
// a consistent set: the copy switches only after every new file is in place.
func (s *Service) syncManifest(ctx context.Context, m *Mirror) error {
	base := s.base(m)
	if base == "" {
		return errNoBase
	}
	p, doc, err := s.inspect(ctx, m.URL)
	if err != nil {
		return err
	}
	if p.Kind != KindManifest {
		return errors.New("по ссылке больше не манифест, а обычный файл")
	}
	files := p.Files
	keep, todo, _ := s.plan(m, files, m.ID+"/"+versionDir(doc.Version)+"/", func(f *File) bool { return m.picked(f.Name) })
	if err := s.downloadAll(ctx, m.ID, files, todo); err != nil {
		return err
	}
	body, err := doc.rewrite(func(name string) (string, bool) {
		for _, f := range files {
			if f.Name == name && f.Mirrored {
				return Link(base, f.Key), true
			}
		}
		return "", false
	}, m.Fields)
	if err != nil {
		return err
	}
	key := m.ID + "/" + manifestName
	if _, err := s.st.PutStream(storage.MirrorBucket, key, bytes.NewReader(body), "", int64(len(body))); err != nil {
		return err
	}
	keep[key] = true
	// The state switches to the new files first, so the latest/ links never
	// point at a file of the old version already removed.
	s.finish(m, doc.Version, files, len(todo))
	if err := s.dropStale(m.ID, keep); err != nil {
		s.log.Warn("mirror: old files stay until the next check", "mirror", m.ID, "err", err)
	}
	return nil
}

// plan marks the picked files, gives them their keys under prefix and tells
// which are still to download; keep lists the keys to hold on to.
func (s *Service) plan(m *Mirror, files []File, prefix string, pick func(*File) bool) (keep map[string]bool, todo []int, picked int) {
	keep = map[string]bool{}
	for i := range files {
		f := &files[i]
		f.Picked = pick(f)
		if !f.Picked {
			continue
		}
		picked++
		f.Key = prefix + f.Name
		keep[f.Key] = true
		if o, err := s.st.Object(storage.MirrorBucket, f.Key); err == nil && same(o, f) {
			f.Mirrored, f.Size = true, o.Size
			continue
		}
		todo = append(todo, i)
	}
	return keep, todo, picked
}

// LatestDir is the folder of a mirror's links that do not change with the
// version: <id>/latest/<file name> is the file of the current version.
const LatestDir = "latest"

// Latest finds the stored file behind a key of the form <id>/latest/<name>.
func (s *Service) Latest(key string) (string, bool) {
	id, rest, ok := strings.Cut(key, "/")
	if !ok {
		return "", false
	}
	name, ok := strings.CutPrefix(rest, LatestDir+"/")
	if !ok || !validName(name) {
		return "", false
	}
	m, err := s.Get(id)
	if err != nil {
		return "", false
	}
	for _, f := range m.State.Files {
		if (f.Name == name || f.Stable == name) && f.Mirrored && f.Key != "" {
			return f.Key, true
		}
	}
	return "", false
}

// syncFile keeps a copy of one file under a stable link. The original is
// opened every time; when its size, ETag and Last-Modified match the copy,
// the download stops right after the headers.
func (s *Service) syncFile(ctx context.Context, m *Mirror) error {
	name := FileName(m.URL)
	if name == "" {
		return errors.New("по ссылке не понять имя файла")
	}
	f := File{Name: name, Source: m.URL, Picked: true, Key: m.ID + "/" + name}
	if len(m.State.Files) == 1 {
		prev := m.State.Files[0]
		f.ETag, f.LastModified = prev.ETag, prev.LastModified
	}
	select {
	case s.dl <- struct{}{}:
	case <-ctx.Done():
		return ctx.Err()
	}
	defer func() { <-s.dl }()
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	st, err := s.fetch.Open(ctx, m.URL, "")
	if err != nil {
		return linkError(err)
	}
	defer st.Body.Close()
	if err := notAPage(st, name); err != nil {
		return err
	}
	version := releaseTag(st.URLs)
	if o, err := s.st.Object(storage.MirrorBucket, f.Key); err == nil &&
		(st.Size < 0 || o.Size == st.Size) && st.ETag == f.ETag && st.LastModified == f.LastModified && (st.ETag != "" || st.LastModified != "") {
		f.Mirrored, f.Size, f.SHA256 = true, o.Size, o.SHA256
		if version == "" {
			version = m.State.Version
		}
		if err := s.dropStale(m.ID, map[string]bool{f.Key: true}); err != nil {
			return err
		}
		s.finish(m, version, []File{f}, 0)
		return nil
	}
	f.Size, f.ETag, f.LastModified = max(st.Size, 0), st.ETag, st.LastModified
	if err := s.store(ctx, cancel, m.ID, &f, st, 1, 1, MaxFile); err != nil {
		return err
	}
	f.Mirrored = true
	if err := s.dropStale(m.ID, map[string]bool{f.Key: true}); err != nil {
		return err
	}
	s.finish(m, version, []File{f}, 1)
	return nil
}

func (s *Service) downloadAll(ctx context.Context, id string, files []File, todo []int) error {
	if len(todo) == 0 {
		return nil
	}
	select {
	case s.dl <- struct{}{}:
	case <-ctx.Done():
		return ctx.Err()
	}
	defer func() { <-s.dl }()
	var used int64
	for _, f := range files {
		if f.Mirrored {
			used += f.Size
		}
	}
	for n, i := range todo {
		f := &files[i]
		left := s.MaxBytes - used
		if left <= 0 || f.Size > left {
			return errMirrorFull(s.MaxBytes)
		}
		if err := s.download(ctx, id, f, n+1, len(todo), min(left, MaxFile)); err != nil {
			return fmt.Errorf("%s: %w", f.Name, err)
		}
		f.Mirrored = true
		used += f.Size
	}
	return nil
}

// dropStale removes the mirror's files that are not in keep: older
// versions and files no longer picked.
func (s *Service) dropStale(id string, keep map[string]bool) error {
	objs, err := s.st.Walk(storage.MirrorBucket)
	if err != nil {
		return err
	}
	var stale []string
	for _, o := range objs {
		if strings.HasPrefix(o.Key, id+"/") && !keep[o.Key] {
			stale = append(stale, o.Key)
		}
	}
	if len(stale) == 0 {
		return nil
	}
	_, err = s.st.DeleteObjects(storage.MirrorBucket, stale, nil)
	return err
}

// same reports whether the stored copy is this file: by checksum when the
// manifest gives one, else by origin and size.
func same(o *storage.Object, f *File) bool {
	if f.SHA256 != "" {
		return o.SHA256 == f.SHA256
	}
	return o.Origin == f.Source && (f.Size <= 0 || o.Size == f.Size)
}

var errStalled = errors.New("загрузка остановилась: сервер пять минут не отдавал данные")

func (s *Service) download(ctx context.Context, id string, f *File, n, count int, limit int64) error {
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	st, err := s.fetch.Open(ctx, f.Source, "")
	if err != nil {
		return linkError(err)
	}
	defer st.Body.Close()
	return s.store(ctx, cancel, id, f, st, n, count, limit)
}

// store writes an opened download of at most limit bytes into the bucket,
// reporting progress, and checks it against the expected checksum and size.
func (s *Service) store(ctx context.Context, cancel context.CancelCauseFunc, id string, f *File, st *fetch.Stream, n, count int, limit int64) error {
	tooBig := fmt.Errorf("файл больше %d ГБ", MaxFile>>30)
	if limit < MaxFile {
		tooBig = errMirrorFull(s.MaxBytes)
	}
	if st.Size > limit || f.Size > limit {
		return tooBig
	}
	total := f.Size
	if total <= 0 {
		total = st.Size
	}
	pr := &progressReader{r: st.Body, report: func(done int64) {
		s.setState(id, func(state *State) {
			state.Progress = &Progress{File: f.Name, Index: n, Count: count, Done: done, Total: total}
		})
	}}
	pr.report(0)
	// A stalled download would hold the slot forever: give up after five
	// minutes without a byte.
	stall := time.AfterFunc(5*time.Minute, func() { cancel(errStalled) })
	defer stall.Stop()
	pr.tick = func() { stall.Reset(5 * time.Minute) }
	o, err := s.st.PutStream(storage.MirrorBucket, f.Key, pr, f.Source, limit)
	if err != nil {
		if errors.Is(context.Cause(ctx), errStalled) {
			return errStalled
		}
		if errors.Is(err, storage.ErrTooLarge) {
			return tooBig
		}
		return err
	}
	if f.SHA256 != "" && o.SHA256 != f.SHA256 {
		_, _ = s.st.DeleteObjects(storage.MirrorBucket, []string{f.Key}, nil)
		return errors.New("контрольная сумма не совпала с манифестом, файл не сохранён")
	}
	if want := max(f.Size, st.Size); want > 0 && o.Size != want {
		_, _ = s.st.DeleteObjects(storage.MirrorBucket, []string{f.Key}, nil)
		return fmt.Errorf("скачалось %d байт из %d, файл не сохранён", o.Size, want)
	}
	f.Size, f.SHA256 = o.Size, o.SHA256
	return nil
}

// progressReader reports how much was read, at most once a second.
type progressReader struct {
	r      io.Reader
	done   int64
	last   time.Time
	report func(done int64)
	tick   func()
}

func (p *progressReader) Read(b []byte) (int, error) {
	n, err := p.r.Read(b)
	if n > 0 {
		p.done += int64(n)
		if p.tick != nil {
			p.tick()
		}
		if time.Since(p.last) > time.Second {
			p.last = time.Now()
			p.report(p.done)
		}
	}
	return n, err
}
