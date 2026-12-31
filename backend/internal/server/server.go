package server

import (
	"context"
	"crypto/subtle"
	"io/fs"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"mrsmith/internal/apperr"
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
	"mrsmith/internal/rulesets"
	"mrsmith/internal/storage"
	"mrsmith/internal/store"
	"mrsmith/internal/telemetry"
)

type Deps struct {
	Config   *config.Config
	DB       *store.DB
	Auth     *auth.Service
	Rulesets *rulesets.Manager
	Storage  *storage.Service
	Audit    *audit.Service
	Fetch    *fetch.Client
	// Downloads counts public fetches; Telegram is nil when not configured.
	Downloads *downloads.Recorder
	Telegram  *notify.Telegram
	// Backups is nil when the build has none (tests).
	Backups *backup.Service
	// Mirrors keeps copies of program releases; nil turns the API off.
	Mirrors *mirror.Service
	// IPInfo tells who owns a network; Catalog lists MetaCubeX lists.
	// nil turns their API off.
	IPInfo  *ipinfo.Service
	Catalog *catalog.Service
	// Nodes are servers with the agent; nil turns the agent API off.
	Nodes *nodes.Service
	Certs *certs.Service
	// Guard is the node protection profile and the block lists.
	Guard *guard.Service
	// Telemetry keeps Xray summaries and CrowdSec bans from the nodes.
	Telemetry *telemetry.Store
	Log       *slog.Logger
	Version   string
	UI        fs.FS
	// Ctx bounds background work started by requests; cancel it on shutdown.
	Ctx context.Context
}

type Server struct {
	cfg     *config.Config
	db      *store.DB
	auth    *auth.Service
	rs      *rulesets.Manager
	st      *storage.Service
	audit   *audit.Service
	fetch   *fetch.Client
	dl      *downloads.Recorder
	tg      *notify.Telegram
	tell    func(html string) // to Telegram; nil without it
	bk      *backup.Service
	mirrors *mirror.Service
	ipinfo  *ipinfo.Service
	catalog *catalog.Service
	nodes   *nodes.Service
	certs   *certs.Service
	guard   *guard.Service
	tm      *telemetry.Store
	agents  *auth.Limiter // failed enrollment codes per IP
	agentFS agentFiles
	log     *slog.Logger
	version string
	bg      context.Context
	api     *http.ServeMux
	spa     *spa
	handler http.Handler
	builds  sync.WaitGroup // background builds started by requests
	laterMu sync.Mutex     // what is put off in «Внимание»
	rep     repCache       // block list checks of node addresses
	owners  sync.Map       // ruleset ID -> ownersCache
	taking  sync.Map       // node ID -> chan: its report is being taken
}

func New(d Deps) (*Server, error) {
	s := &Server{
		cfg: d.Config, db: d.DB, auth: d.Auth, rs: d.Rulesets, st: d.Storage, audit: d.Audit, fetch: d.Fetch,
		dl: d.Downloads, tg: d.Telegram, bk: d.Backups, mirrors: d.Mirrors, ipinfo: d.IPInfo, catalog: d.Catalog, nodes: d.Nodes, certs: d.Certs, guard: d.Guard, tm: d.Telemetry, log: d.Log,
		agents: auth.NewLimiter(10, 15*time.Minute, 5*time.Minute, 24*time.Hour), agentFS: agentFiles{dir: d.Config.AgentDir}, version: d.Version, bg: d.Ctx, api: http.NewServeMux(),
	}
	if s.tg != nil {
		s.tell = s.tg.Enqueue
	}
	if s.nodes != nil {
		s.nodes.OnReturn = s.nodeReturned
	}
	var err error
	if s.spa, err = newSPA(d.UI, d.Config.PanelPath); err != nil {
		return nil, err
	}
	s.routes()
	s.handler = s.withBase(http.HandlerFunc(s.dispatch))
	return s, nil
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) { s.handler.ServeHTTP(w, r) }

// dispatch splits public content (/r, /f) from the panel, which may live
// under a secret path.
func (s *Server) dispatch(w http.ResponseWriter, r *http.Request) {
	p := r.URL.Path
	panel := s.cfg.PanelPath
	switch {
	case p == "/healthz":
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = w.Write([]byte("ok\n"))
	case strings.HasPrefix(p, "/r/"):
		s.serveRuleset(w, r)
	case strings.HasPrefix(p, "/f/"):
		s.serveFile(w, r)
	case strings.HasPrefix(p, "/agent/"):
		s.serveAgent(w, r)
	case strings.HasPrefix(p, panel+"api/"):
		setAPIHeaders(w.Header())
		r2 := r.Clone(r.Context())
		r2.URL.Path = "/" + strings.TrimPrefix(p, panel)
		r2.URL.RawPath = ""
		s.api.ServeHTTP(mayPack(w, r2), r2)
	case strings.HasPrefix(p, panel) || p+"/" == panel:
		setPanelHeaders(w.Header())
		s.spa.ServeHTTP(w, r)
	default:
		http.NotFound(w, r)
	}
}

type ctxKey int

const (
	ctxSession ctxKey = iota
	ctxUser
)

func sessionFrom(r *http.Request) *auth.Session { return r.Context().Value(ctxSession).(*auth.Session) }
func userFrom(r *http.Request) *auth.User       { return r.Context().Value(ctxUser).(*auth.User) }

func (s *Server) cookieName() string {
	if s.cfg.CookieSecure {
		return "__Host-mrsmith"
	}
	return "mrsmith_session"
}

// sameOriginRequest rejects state-changing requests from other sites using
// Fetch Metadata. Browsers that do not send it still face the CSRF token.
func sameOriginRequest(r *http.Request) bool {
	switch r.Header.Get("Sec-Fetch-Site") {
	case "", "same-origin", "none":
		return true
	}
	return false
}

func safeMethod(m string) bool { return m == http.MethodGet || m == http.MethodHead }

type handlerFunc func(w http.ResponseWriter, r *http.Request) error

// public wraps handlers that need no session (login).
func (s *Server) public(h handlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !safeMethod(r.Method) && (!sameOriginRequest(r) || r.Header.Get("X-Requested-With") != "MRSmith") {
			s.writeError(w, r, apperr.New(http.StatusForbidden, "запрос отклонён: неверный источник"))
			return
		}
		if err := h(w, r); err != nil {
			s.writeError(w, r, err)
		}
	}
}

// authed requires a valid session, and a CSRF token for unsafe methods.
func (s *Server) authed(h handlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		c, err := r.Cookie(s.cookieName())
		if err != nil {
			s.writeError(w, r, auth.ErrNoSession)
			return
		}
		sess, user, err := s.auth.Authenticate(c.Value)
		if err != nil {
			s.clearCookie(w)
			s.writeError(w, r, err)
			return
		}
		if !safeMethod(r.Method) {
			tok := r.Header.Get("X-CSRF-Token")
			if !sameOriginRequest(r) || subtle.ConstantTimeCompare([]byte(tok), []byte(sess.CSRF)) != 1 {
				s.writeError(w, r, apperr.New(http.StatusForbidden, "запрос отклонён: устаревшая страница, обновите её"))
				return
			}
		}
		ctx := context.WithValue(r.Context(), ctxSession, sess)
		ctx = context.WithValue(ctx, ctxUser, user)
		if err := h(w, r.WithContext(ctx)); err != nil {
			s.writeError(w, r, err)
		}
	}
}

func (s *Server) setCookie(w http.ResponseWriter, token string) {
	http.SetCookie(w, &http.Cookie{
		Name:     s.cookieName(),
		Value:    token,
		Path:     "/",
		MaxAge:   int(s.cfg.SessionTTL.Seconds()),
		HttpOnly: true,
		Secure:   s.cfg.CookieSecure,
		SameSite: http.SameSiteStrictMode,
	})
}

func (s *Server) clearCookie(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{
		Name: s.cookieName(), Value: "", Path: "/", MaxAge: -1,
		HttpOnly: true, Secure: s.cfg.CookieSecure, SameSite: http.SameSiteStrictMode,
	})
}

func (s *Server) routes() {
	a := s.api
	a.HandleFunc("POST /api/auth/login", s.public(s.handleLogin))
	a.HandleFunc("POST /api/auth/logout", s.authed(s.handleLogout))
	a.HandleFunc("GET /api/auth/me", s.authed(s.handleMe))
	a.HandleFunc("POST /api/auth/password", s.authed(s.handlePassword))
	a.HandleFunc("POST /api/auth/totp/setup", s.authed(s.handleTOTPSetup))
	a.HandleFunc("POST /api/auth/totp/enable", s.authed(s.handleTOTPEnable))
	a.HandleFunc("POST /api/auth/totp/disable", s.authed(s.handleTOTPDisable))
	a.HandleFunc("POST /api/auth/username", s.authed(s.handleUsername))
	a.HandleFunc("GET /api/auth/sessions", s.authed(s.handleSessions))
	a.HandleFunc("DELETE /api/auth/sessions/{id}", s.authed(s.handleRevokeSession))

	a.HandleFunc("GET /api/downloads", s.authed(s.handleDownloads))
	a.HandleFunc("DELETE /api/downloads", s.authed(s.handleClearDownloads))
	a.HandleFunc("GET /api/integrations", s.authed(s.handleIntegrations))
	a.HandleFunc("PUT /api/integrations/spare-proxy", s.authed(s.handleSpareProxy))
	a.HandleFunc("POST /api/integrations/telegram/test", s.authed(s.handleTelegramTest))
	a.HandleFunc("PUT /api/integrations/telegram/notices", s.authed(s.handleTelegramNotice))

	a.HandleFunc("GET /api/backups", s.authed(s.handleBackups))
	a.HandleFunc("PUT /api/backups/settings", s.authed(s.handleBackupSettings))
	a.HandleFunc("PUT /api/backups/password", s.authed(s.handleBackupPassword))
	a.HandleFunc("POST /api/backups", s.authed(s.handleCreateBackup))
	a.HandleFunc("POST /api/backups/restore", s.authed(s.handleRestoreBackup))
	a.HandleFunc("POST /api/backups/dismiss", s.authed(s.handleDismissBackup))
	a.HandleFunc("POST /api/backups/send", s.authed(s.handleSendBackup))
	a.HandleFunc("DELETE /api/backups/send", s.authed(s.handleDropUnsent))
	a.HandleFunc("POST /api/backups/upload", s.authed(s.handleUploadBackup))
	a.HandleFunc("GET /api/backups/files/{name}", s.authed(s.handleDownloadBackup))
	a.HandleFunc("DELETE /api/backups/files/{name}", s.authed(s.handleDeleteBackup))

	a.HandleFunc("GET /api/overview", s.authed(s.handleOverview))
	a.HandleFunc("GET /api/events", s.authed(s.handleEvents))
	a.HandleFunc("GET /api/attention", s.authed(s.handleAttention))
	a.HandleFunc("GET /api/shares", s.authed(s.handleShares))
	a.HandleFunc("PUT /api/attention/later", s.authed(s.handleAttentionLater))

	a.HandleFunc("GET /api/rulesets", s.authed(s.handleRulesets))
	a.HandleFunc("POST /api/rulesets", s.authed(s.handleCreateRuleset))
	a.HandleFunc("POST /api/rulesets/sources/upload", s.authed(s.handleSourceUpload))
	a.HandleFunc("POST /api/rulesets/bulk", s.authed(s.handleBulkRulesets))
	a.HandleFunc("GET /api/rulesets/{id}", s.authed(s.handleRuleset))
	a.HandleFunc("PUT /api/rulesets/{id}", s.authed(s.handleUpdateRuleset))
	a.HandleFunc("DELETE /api/rulesets/{id}", s.authed(s.handleDeleteRuleset))
	a.HandleFunc("POST /api/rulesets/{id}/refresh", s.authed(s.handleRefreshRuleset))
	a.HandleFunc("GET /api/rulesets/{id}/entries", s.authed(s.handleEntries))
	a.HandleFunc("POST /api/rulesets/{id}/entries", s.authed(s.handleEditEntries))
	a.HandleFunc("POST /api/rulesets/{id}/entries/replace", s.authed(s.handleReplaceEntry))
	a.HandleFunc("POST /api/rulesets/{id}/overrides/clear", s.authed(s.handleClearOverrides))
	a.HandleFunc("POST /api/rulesets/{id}/exclude/preview", s.authed(s.handlePreviewExclusion))
	a.HandleFunc("POST /api/rulesets/{id}/token", s.authed(s.handleRotateToken))
	a.HandleFunc("GET /api/rulesets/{id}/events", s.authed(s.handleRulesetEvents))
	a.HandleFunc("GET /api/rulesets/{id}/events/{event}/diff", s.authed(s.handleEventDiff))
	a.HandleFunc("GET /api/rulesets/{id}/download/{format}", s.authed(s.handleDownloadOutput))

	a.HandleFunc("POST /api/convert", s.authed(s.handleConvert))

	a.HandleFunc("GET /api/audit/candidates", s.authed(s.handleAuditCandidates))
	a.HandleFunc("GET /api/audit/lookup", s.authed(s.handleAuditLookup))
	a.HandleFunc("POST /api/audit/lookup/remove", s.authed(s.handleAuditLookupRemove))
	a.HandleFunc("POST /api/audit", s.authed(s.handleAuditRun))
	a.HandleFunc("GET /api/audit/{id}", s.authed(s.handleAuditReport))
	a.HandleFunc("GET /api/audit/{id}/findings", s.authed(s.handleAuditFindings))
	a.HandleFunc("POST /api/audit/{id}/fix", s.authed(s.handleAuditFix))

	a.HandleFunc("GET /api/mirrors", s.authed(s.handleMirrors))
	a.HandleFunc("POST /api/mirrors", s.authed(s.handleCreateMirror))
	a.HandleFunc("POST /api/mirrors/inspect", s.authed(s.handleInspectMirror))
	a.HandleFunc("GET /api/mirrors/{id}", s.authed(s.handleMirror))
	a.HandleFunc("PUT /api/mirrors/{id}", s.authed(s.handleUpdateMirror))
	a.HandleFunc("DELETE /api/mirrors/{id}", s.authed(s.handleDeleteMirror))
	a.HandleFunc("POST /api/mirrors/{id}/sync", s.authed(s.handleSyncMirror))

	a.HandleFunc("GET /api/ipinfo", s.authed(s.handleIPInfo))
	a.HandleFunc("PUT /api/ipinfo", s.authed(s.handleIPInfoSettings))
	a.HandleFunc("POST /api/ipinfo/update", s.authed(s.handleIPInfoUpdate))
	a.HandleFunc("POST /api/ipinfo/lookup", s.authed(s.handleIPLookup))
	a.HandleFunc("GET /api/ipinfo/as", s.authed(s.handleFindAS))
	a.HandleFunc("GET /api/rulesets/{id}/owners", s.authed(s.handleOwners))

	a.HandleFunc("GET /api/nodes", s.authed(s.handleNodes))
	a.HandleFunc("POST /api/nodes/codes", s.authed(s.handleNodeCode))
	a.HandleFunc("GET /api/nodes/settings", s.authed(s.handleNodeSettings))
	a.HandleFunc("PUT /api/nodes/settings", s.authed(s.handleSetNodeSettings))
	a.HandleFunc("PUT /api/nodes/order", s.authed(s.handleArrangeNodes))
	a.HandleFunc("POST /api/nodes/kept/{id}/restore", s.authed(s.handleRestoreNode))
	a.HandleFunc("DELETE /api/nodes/kept/{id}", s.authed(s.handleEraseNode))
	a.HandleFunc("GET /api/nodes/{id}", s.authed(s.handleNode))
	a.HandleFunc("PATCH /api/nodes/{id}", s.authed(s.handleRenameNode))
	a.HandleFunc("DELETE /api/nodes/{id}", s.authed(s.handleDeleteNode))
	a.HandleFunc("GET /api/nodes/fleet", s.authed(s.handleFleet))
	a.HandleFunc("GET /api/nodes/agents", s.authed(s.handleAgents))
	a.HandleFunc("POST /api/nodes/agents", s.authed(s.handleUpdateAgents))
	a.HandleFunc("GET /api/nodes/{id}/metrics", s.authed(s.handleNodeMetrics))
	a.HandleFunc("GET /api/nodes/{id}/live", s.authed(s.handleNodeLive))
	a.HandleFunc("GET /api/nodes/{id}/attacks", s.authed(s.handleNodeAttacks))
	a.HandleFunc("GET /api/nodes/{id}/breaks", s.authed(s.handleNodeBreaks))
	a.HandleFunc("GET /api/nodes/{id}/packages", s.authed(s.handleNodePackages))
	a.HandleFunc("GET /api/nodes/{id}/containers", s.authed(s.handleNodeContainers))
	a.HandleFunc("GET /api/nodes/{id}/containers/{name}/log", s.authed(s.handleContainerLog))
	a.HandleFunc("GET /api/nodes/{id}/install", s.authed(s.handleInstallOptions))
	a.HandleFunc("PUT /api/nodes/{id}/protect", s.authed(s.handleNodeProtect))
	a.HandleFunc("PUT /api/nodes/{id}/torrents", s.authed(s.handleNodeTorrents))
	a.HandleFunc("GET /api/torrents", s.authed(s.handleTorrents))
	a.HandleFunc("PUT /api/torrents/ports", s.authed(s.handleTorrentPorts))
	a.HandleFunc("GET /api/torrents/report", s.authed(s.handleTorrentReport))
	a.HandleFunc("PUT /api/nodes/{id}/domain", s.authed(s.handleNodeDomain))
	a.HandleFunc("GET /api/nodes/{id}/reputation", s.authed(s.handleNodeReputation))
	a.HandleFunc("GET /api/guard", s.authed(s.handleGuard))
	a.HandleFunc("PUT /api/guard/settings", s.authed(s.handleGuardSettings))
	a.HandleFunc("POST /api/guard/update", s.authed(s.handleGuardUpdate))
	a.HandleFunc("POST /api/guard/pass", s.authed(s.handleGuardPass))
	a.HandleFunc("GET /api/nodes/{id}/jobs", s.authed(s.handleJobs))
	a.HandleFunc("POST /api/nodes/{id}/jobs", s.authed(s.handleCreateJob))
	a.HandleFunc("GET /api/nodes/{id}/jobs/{job}", s.authed(s.handleJob))

	a.HandleFunc("GET /api/certs", s.authed(s.handleCerts))
	a.HandleFunc("POST /api/certs", s.authed(s.handleCreateCert))
	a.HandleFunc("PUT /api/certs/settings", s.authed(s.handleCertSettings))
	a.HandleFunc("POST /api/certs/accounts", s.authed(s.handleCreateDNSAccount))
	a.HandleFunc("DELETE /api/certs/accounts/{id}", s.authed(s.handleDeleteDNSAccount))
	a.HandleFunc("GET /api/certs/{id}", s.authed(s.handleCert))
	a.HandleFunc("PUT /api/certs/{id}", s.authed(s.handleUpdateCert))
	a.HandleFunc("DELETE /api/certs/{id}", s.authed(s.handleDeleteCert))
	a.HandleFunc("POST /api/certs/{id}/renew", s.authed(s.handleRenewCert))
	a.HandleFunc("GET /api/certs/{id}/files/{file}", s.authed(s.handleCertFile))

	a.HandleFunc("GET /api/xray", s.authed(s.handleXray))
	a.HandleFunc("GET /api/xray/dests", s.authed(s.handleXrayDests))
	a.HandleFunc("GET /api/xray/dest", s.authed(s.handleXrayDest))
	a.HandleFunc("GET /api/xray/visits", s.authed(s.handleXrayVisits))
	a.HandleFunc("GET /api/xray/visit", s.authed(s.handleXrayVisit))
	a.HandleFunc("GET /api/xray/clients", s.authed(s.handleXrayClients))
	a.HandleFunc("GET /api/xray/rejects", s.authed(s.handleXrayRejects))
	a.HandleFunc("GET /api/xray/errors", s.authed(s.handleXrayErrors))
	a.HandleFunc("DELETE /api/xray/errors", s.authed(s.handleClearXrayErrors))
	a.HandleFunc("GET /api/xray/russian", s.authed(s.handleRussian))
	a.HandleFunc("PUT /api/xray/russian", s.authed(s.handleRussianSet))
	a.HandleFunc("GET /api/xray/russian/list", s.authed(s.handleRussianList))
	a.HandleFunc("GET /api/security/decisions", s.authed(s.handleDecisions))
	a.HandleFunc("POST /api/security/unban", s.authed(s.handleUnban))
	a.HandleFunc("GET /api/security/alerts", s.authed(s.handleAlerts))
	a.HandleFunc("GET /api/security/lists", s.authed(s.handleBlockLists))
	a.HandleFunc("GET /api/security/map", s.authed(s.handleMap))
	a.HandleFunc("GET /api/security/map/settings", s.authed(s.handleMapSettings))
	a.HandleFunc("PUT /api/security/map/settings", s.authed(s.handleSaveMapSettings))
	a.HandleFunc("GET /api/security/map/iss", s.authed(s.handleISS))
	a.HandleFunc("GET /api/security/map/heat", s.authed(s.handleMapHeat))

	a.HandleFunc("GET /api/catalog", s.authed(s.handleCatalog))
	a.HandleFunc("POST /api/catalog/preview", s.authed(s.handleCatalogPreview))

	a.HandleFunc("GET /api/buckets", s.authed(s.handleBuckets))
	a.HandleFunc("POST /api/buckets", s.authed(s.handleCreateBucket))
	a.HandleFunc("PATCH /api/buckets/{name}", s.authed(s.handleUpdateBucket))
	a.HandleFunc("DELETE /api/buckets/{name}", s.authed(s.handleDeleteBucket))
	a.HandleFunc("GET /api/buckets/{name}/list", s.authed(s.handleListObjects))
	a.HandleFunc("POST /api/buckets/{name}/upload", s.authed(s.handleUpload))
	a.HandleFunc("GET /api/buckets/{name}/object", s.authed(s.handleGetObject))
	a.HandleFunc("POST /api/buckets/{name}/delete", s.authed(s.handleDeleteObjects))
	a.HandleFunc("POST /api/buckets/{name}/rename", s.authed(s.handleRenameObject))
	a.HandleFunc("PUT /api/buckets/{name}/text", s.authed(s.handleSaveText))

	a.HandleFunc("/api/", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusNotFound, errorBody{Error: "нет такого метода API"})
	})
}
