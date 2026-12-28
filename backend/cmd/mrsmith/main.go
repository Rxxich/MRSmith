// Command mrsmith runs the rule-provider panel.
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"mrsmith/internal/audit"
	"mrsmith/internal/auth"
	"mrsmith/internal/backup"
	"mrsmith/internal/catalog"
	"mrsmith/internal/certs"
	"mrsmith/internal/config"
	"mrsmith/internal/downloads"
	"mrsmith/internal/fetch"
	"mrsmith/internal/guard"
	"mrsmith/internal/ipinfo"
	"mrsmith/internal/mirror"
	"mrsmith/internal/nodes"
	"mrsmith/internal/notify"
	"mrsmith/internal/prefs"
	"mrsmith/internal/rules"
	"mrsmith/internal/rulesets"
	"mrsmith/internal/secret"
	"mrsmith/internal/server"
	"mrsmith/internal/storage"
	"mrsmith/internal/store"
	"mrsmith/internal/telemetry"
	"mrsmith/internal/version"
	"mrsmith/internal/webui"
)

func main() {
	cmd := "serve"
	if len(os.Args) > 1 {
		cmd = os.Args[1]
	}
	var err error
	switch cmd {
	case "serve":
		err = serve()
	case "healthcheck":
		err = healthcheck()
	case "prepare-backup-dir":
		dir := "/backup"
		if len(os.Args) > 2 {
			dir = os.Args[2]
		}
		prepareBackupDir(dir)
	case "reset-password":
		name := ""
		if len(os.Args) > 2 {
			name = os.Args[2]
		}
		err = resetPassword(name)
	case "version", "--version", "-v":
		fmt.Println(version.Version)
	default:
		err = fmt.Errorf("неизвестная команда %q; доступны: serve, healthcheck, reset-password, prepare-backup-dir, version", cmd)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "mrsmith:", err)
		os.Exit(1)
	}
}

func newLogger(level string) *slog.Logger {
	var l slog.Level
	switch strings.ToLower(level) {
	case "debug":
		l = slog.LevelDebug
	case "warn":
		l = slog.LevelWarn
	case "error":
		l = slog.LevelError
	default:
		l = slog.LevelInfo
	}
	return slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: l}))
}

func openDB(cfg *config.Config) (*store.DB, error) {
	if err := os.MkdirAll(cfg.DataDir, 0o700); err != nil {
		return nil, fmt.Errorf("каталог данных %s: %w", cfg.DataDir, err)
	}
	db, err := store.Open(filepath.Join(cfg.DataDir, "mrsmith.db"))
	if err != nil {
		return nil, fmt.Errorf("база данных: %w (если панель запущена, остановите её)", err)
	}
	return db, nil
}

func serve() error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	log := newLogger(cfg.LogLevel)
	db, err := openDB(cfg)
	if err != nil {
		return err
	}
	defer db.Close()

	authSvc := auth.New(db, cfg.SessionTTL, cfg.SessionIdle)
	if _, _, err := authSvc.Bootstrap(os.Stdout); err != nil {
		return err
	}
	for _, k := range []string{"MRSMITH_ADMIN_USER", "MRSMITH_ADMIN_PASSWORD"} {
		if os.Getenv(k) != "" {
			log.Warn("переменная больше не используется: логин и пароль создаются при первом запуске, уберите её из .env", "var", k)
		}
	}
	st, err := storage.New(db, cfg.DataDir, cfg.MaxUploadBytes)
	if err != nil {
		return err
	}
	fetcher := fetch.New(cfg.FetchTimeout, cfg.MaxFetchBytes, cfg.AllowPrivateFetch, cfg.FetchAllow, version.Version,
		fetch.WithGitHubProxy(cfg.GitHubProxy),
		fetch.WithSpareProxy(fetch.Spare{Proxy: cfg.SpareProxy, On: func() bool { return prefs.Load(db).SpareProxy }, Log: log}))
	if cfg.GitHubProxy != nil {
		log.Info("GitHub загружается через прокси", "proxy", cfg.GitHubProxy.String())
	}
	mgr, err := rulesets.NewManager(db, st, fetcher, cfg.DataDir, cfg.MaxFetchBytes, log)
	if err != nil {
		return err
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	var tg *notify.Telegram
	if cfg.Telegram.Enabled() {
		tg = notify.NewTelegram(cfg.Telegram.Token, cfg.Telegram.Chats, cfg.Telegram.Proxy, log)
		mgr.OnChange(func(rs *rulesets.Ruleset, ev *rulesets.Event) {
			if !prefs.Load(db).Tells(prefs.TellChanges) {
				return
			}
			files := make([]string, 0, len(rs.Formats))
			for _, f := range rs.Formats {
				if o, ok := rs.State.Outputs[f]; ok && o.Error == "" {
					files = append(files, rs.Slug+"."+string(f))
				}
			}
			if len(files) == 0 {
				files = append(files, rs.Slug+"."+string(rules.OutMRS))
			}
			tg.Enqueue(notify.ChangeMessage(notify.Change{
				Name: rs.Name, Files: files, Trigger: ev.Trigger,
				Added: ev.Added, Removed: ev.Removed, Total: ev.Total,
				SampleAdded: ev.SampleAdded, SampleRemoved: ev.SampleRemoved, Warning: ev.Message,
			}))
		})
		mgr.OnFailure(func(rs *rulesets.Ruleset, recovered bool) {
			if !prefs.Load(db).Tells(prefs.TellErrors) {
				return
			}
			if recovered {
				tg.Enqueue(notify.RecoveredMessage(rs.Name))
				return
			}
			tg.Enqueue(notify.FailureMessage(notify.Failure{
				Name: rs.Name, Error: rs.Retry.Error, Retries: mgr.RetryDelays(), Next: time.Until(rs.State.NextRunAt),
			}))
		})
		go tg.Run(ctx)
		proxy := "нет"
		if cfg.Telegram.Proxy != nil {
			proxy = cfg.Telegram.Proxy.String()
		}
		log.Info("уведомления в Telegram включены", "recipients", len(cfg.Telegram.Chats), "proxy", proxy)
	}
	dl := downloads.New(db, mgr, st, log)

	var tgFiles backup.Telegram
	if tg != nil {
		tgFiles = tg
	}
	box, err := secret.Open(cfg.DataDir)
	if err != nil {
		return err
	}
	bk := backup.New(ctx, backup.Options{Dir: cfg.BackupDir, PublicURL: cfg.PublicURL, Version: version.Version, TelegramMax: notify.MaxFile, Box: box},
		db, mgr, st, tgFiles, log)
	if st := bk.Status(); st.Ready {
		log.Info("бэкапы сохраняются в папку", "dir", cfg.BackupDir, "files", len(st.Files))
	} else {
		log.Info("папка для бэкапов не готова", "dir", cfg.BackupDir, "problem", st.Problem)
	}
	go bk.Run(ctx)

	mirrors, err := mirror.New(ctx, db, st, fetcher, cfg.PublicURL, log)
	if err != nil {
		return err
	}
	mirrors.GitHubToken = cfg.GitHubToken
	// Backups keep the mirrors' settings, not their files: after a restore
	// the files are downloaded again.
	bk.OnRestored(mirrors.Reset)
	mirrors.OnEvent = func(e mirror.Event) {
		mgr.AddEvent(&rulesets.Event{
			RulesetName: e.Name, Mirror: e.ID, Kind: e.Kind, Trigger: "mirror",
			Version: e.Version, Added: e.Downloaded, Total: e.Files, Message: e.Message,
		})
	}
	go mirrors.Run(ctx)

	ipi, err := ipinfo.New(filepath.Join(cfg.DataDir, "ipinfo"), fetcher, log)
	if err != nil {
		return err
	}
	ipi.Settings = func() ipinfo.Settings {
		p := prefs.Load(db)
		return ipinfo.Settings{Enabled: !p.IPInfoOff, Cities: p.IPCities, Precise: p.IPPrecise}
	}
	ipi.Save = func(in ipinfo.Settings) error {
		_, err := prefs.Update(db, func(p *prefs.Prefs) { p.IPInfoOff, p.IPCities, p.IPPrecise = !in.Enabled, in.Cities, in.Precise })
		return err
	}
	go ipi.Run(ctx)
	cat := catalog.New(fetcher, cfg.GitHubToken, log)
	nodeSvc, err := nodes.New(db, box, log)
	if err != nil {
		return err
	}
	certSvc := certs.New(db, box, log, certs.Options{Directory: cfg.ACMEDirectory, Resolvers: cfg.ACMEResolvers, UserAgent: "MRSmith/" + version.Version})
	certSvc.NodeExists = func(id string) bool { _, err := nodeSvc.Get(id); return err == nil }
	certSvc.SingleSlot = func(node, target string) bool {
		v, err := nodeSvc.Get(node)
		if err != nil {
			return target == "remnanode"
		}
		for _, t := range v.Info.Targets {
			if t.Name == target {
				return !strings.Contains(t.Path, "{name}")
			}
		}
		return target == "remnanode"
	}
	if tg != nil {
		certSvc.Notify = func(html string) {
			if prefs.Load(db).Tells(prefs.TellCert) {
				tg.Enqueue(html)
			}
		}
		nodeSvc.OnAttack = func(n nodes.AttackNotice) {
			if !prefs.Load(db).Tells(prefs.TellAttack) {
				return
			}
			a := n.Attack
			tg.Enqueue(notify.AttackMessage(notify.Attack{
				Node: n.Name, Kinds: a.Kinds, Start: a.Start, End: a.End,
				RxPps: a.RxPps, RxBps: a.RxBps, Dropped: a.Dropped, Full: a.Full,
			}))
		}
	}
	if cfg.ACMEDirectory != "" {
		log.Warn("сертификаты выпускает не Let's Encrypt, а тестовый центр", "directory", cfg.ACMEDirectory)
	}
	go certSvc.Run(ctx)
	tm, err := telemetry.Open(filepath.Join(cfg.DataDir, "telemetry.db"), cfg.TelemetryDays)
	if err != nil {
		return err
	}
	tm.Memo = 15 * time.Second
	defer tm.Close()
	dl.Owners = server.DownloadOwners(tm, nodeSvc, cfg.PublicURL)
	go dl.Run(ctx)
	go func() {
		if n, err := tm.PackOld(ctx); err != nil && ctx.Err() == nil {
			log.Warn("старые логи Xray не сжаты", "err", err)
		} else if n > 0 {
			log.Info("старые логи Xray сжаты", "count", n)
		}
		for wait := time.Minute; ; wait = time.Hour {
			select {
			case <-ctx.Done():
				return
			case <-time.After(wait):
			}
			if _, err := tm.Roll(ctx); err != nil && ctx.Err() == nil {
				log.Warn("логи Xray не сложены по часам", "err", err)
			}
		}
	}()
	go func() {
		t := time.NewTicker(6 * time.Hour)
		defer t.Stop()
		for {
			if err := tm.Prune(); err != nil {
				log.Warn("старые журналы нод не удалены", "err", err)
			}
			select {
			case <-ctx.Done():
				return
			case <-t.C:
			}
		}
	}()
	guardSvc, err := guard.New(db, fetcher, filepath.Join(cfg.DataDir, "blocklists"), log)
	if err != nil {
		return err
	}
	go guardSvc.Run(ctx)
	bk.OnServers(func() {
		if err := nodeSvc.Reload(); err != nil {
			log.Warn("ноды после восстановления не прочитаны", "err", err)
		}
		certSvc.Wake()
		go guardSvc.UpdateDue(ctx, true) // the lists themselves are not in the archive
	})
	if err := nodeSvc.OpenHistory(filepath.Join(cfg.DataDir, "nodes-metrics.db")); err != nil {
		log.Warn("не открыта история графиков нод: графики будут только в памяти", "err", err)
	}
	defer nodeSvc.CloseHistory()
	defer nodeSvc.SaveSeen()

	srv, err := server.New(server.Deps{
		Config: cfg, DB: db, Auth: authSvc, Rulesets: mgr, Storage: st, Fetch: fetcher,
		Audit:     audit.New(mgr, st, cfg.MaxFetchBytes),
		Downloads: dl, Telegram: tg, Backups: bk, Mirrors: mirrors, IPInfo: ipi, Catalog: cat, Nodes: nodeSvc, Certs: certSvc, Guard: guardSvc, Telemetry: tm,
		Log: log, Version: version.Version, UI: webui.FS(), Ctx: ctx,
	})
	if err != nil {
		return err
	}
	httpSrv := &http.Server{
		Addr:              cfg.Listen,
		Handler:           srv,
		ReadHeaderTimeout: 15 * time.Second,
		IdleTimeout:       120 * time.Second,
		MaxHeaderBytes:    64 << 10,
		ErrorLog:          slog.NewLogLogger(log.Handler(), slog.LevelWarn),
		BaseContext:       func(net.Listener) context.Context { return ctx },
	}

	go mgr.Run(ctx)
	go srv.RunNotices(ctx)
	go srv.RunKept(ctx)
	go func() {
		t := time.NewTicker(time.Hour)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				authSvc.Cleanup()
			}
		}
	}()

	errc := make(chan error, 1)
	go func() {
		log.Info("MRSmith запущен", "version", version.Version, "listen", cfg.Listen, "panel", cfg.PanelPath, "data", cfg.DataDir)
		errc <- httpSrv.ListenAndServe()
	}()
	select {
	case err := <-errc:
		if !errors.Is(err, http.ErrServerClosed) {
			return err
		}
	case <-ctx.Done():
		log.Info("остановка…")
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		_ = httpSrv.Shutdown(shutdownCtx)
		// Save counts of requests that finished during shutdown.
		dl.Flush()
	}
	return nil
}

func healthcheck() error {
	listen := os.Getenv("MRSMITH_LISTEN")
	if listen == "" {
		listen = ":8080"
	}
	_, port, err := net.SplitHostPort(listen)
	if err != nil {
		return err
	}
	c := &http.Client{Timeout: 3 * time.Second}
	resp, err := c.Get("http://127.0.0.1:" + port + "/healthz")
	if err != nil {
		return err
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("status %d", resp.StatusCode)
	}
	return nil
}

func resetPassword(username string) error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	db, err := openDB(cfg)
	if err != nil {
		return err
	}
	defer db.Close()
	return auth.New(db, cfg.SessionTTL, cfg.SessionIdle).ResetPassword(username, os.Stdout)
}
