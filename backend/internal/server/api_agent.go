package server

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"mrsmith/internal/apperr"
	"mrsmith/internal/nodeproto"
	"mrsmith/internal/nodes"
	"mrsmith/internal/telemetry"
)

// agentArches are the builds the panel hands out.
var agentArches = []string{"amd64", "arm64"}

// agentFiles serves the agent builds from a folder and remembers their
// checksums.
type agentFiles struct {
	dir string
	mu  sync.Mutex
	sum map[string]agentSum
}

type agentSum struct {
	size int64
	mod  time.Time
	hex  string
}

func (a *agentFiles) path(arch string) string {
	return filepath.Join(a.dir, "mrsmith-agent-linux-"+arch)
}

// checksum returns the SHA-256 of a build, or "" when it is missing.
func (a *agentFiles) checksum(arch string) (string, error) {
	fi, err := os.Stat(a.path(arch))
	if err != nil {
		return "", nil
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if c, ok := a.sum[arch]; ok && c.size == fi.Size() && c.mod.Equal(fi.ModTime()) {
		return c.hex, nil
	}
	f, err := os.Open(a.path(arch))
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	if a.sum == nil {
		a.sum = map[string]agentSum{}
	}
	sum := hex.EncodeToString(h.Sum(nil))
	a.sum[arch] = agentSum{size: fi.Size(), mod: fi.ModTime(), hex: sum}
	return sum, nil
}

// available lists the architectures that have a build.
func (a *agentFiles) available() []string {
	out := []string{}
	for _, arch := range agentArches {
		if _, err := os.Stat(a.path(arch)); err == nil {
			out = append(out, arch)
		}
	}
	return out
}

// serveAgent answers the node agents and the install script. It is outside
// the panel path and has no session: agents use their own token.
func (s *Server) serveAgent(w http.ResponseWriter, r *http.Request) {
	h := w.Header()
	h.Set("Cache-Control", "no-store")
	h.Set("Content-Security-Policy", "default-src 'none'; sandbox")
	if s.nodes == nil {
		http.NotFound(w, r)
		return
	}
	p := r.URL.Path
	var err error
	switch {
	case p == nodeproto.PathInstall && safeMethod(r.Method):
		err = s.serveInstallScript(w, r)
	case strings.HasPrefix(p, nodeproto.PathBinary) && safeMethod(r.Method):
		err = s.serveAgentBinary(w, r, strings.TrimPrefix(p, nodeproto.PathBinary))
	case p == nodeproto.PathEnroll && r.Method == http.MethodPost:
		err = s.agentEnroll(w, r)
	case p == nodeproto.PathSync && r.Method == http.MethodPost:
		err = s.agentSync(w, r)
	case p == nodeproto.PathCert && r.Method == http.MethodPost:
		err = s.agentCert(w, r)
	case p == nodeproto.PathList && r.Method == http.MethodPost:
		err = s.agentList(w, r)
	case p == nodeproto.PathWait && r.Method == http.MethodPost:
		err = s.agentWait(w, r)
	case p == nodeproto.PathLive && r.Method == http.MethodPost:
		err = s.agentLive(w, r)
	case p == nodeproto.PathAnswer && r.Method == http.MethodPost:
		err = s.agentAnswer(w, r)
	case p == nodeproto.PathNear && r.Method == http.MethodPost:
		err = s.agentNear(w, r)
	case p == nodeproto.PathAddress && r.Method == http.MethodPost:
		err = s.agentAddress(w, r)
	default:
		http.NotFound(w, r)
		return
	}
	if err != nil {
		s.writeError(w, r, err)
	}
}

func (s *Server) serveAgentBinary(w http.ResponseWriter, r *http.Request, name string) error {
	name, wantSum := strings.CutSuffix(name, ".sha256")
	arch, ok := strings.CutPrefix(name, "linux-")
	if !ok || (arch != "amd64" && arch != "arm64") {
		return apperr.NotFound("нет такой сборки агента")
	}
	sum, err := s.agentFS.checksum(arch)
	if err != nil {
		return err
	}
	if sum == "" {
		return apperr.NotFound("в этой установке панели нет сборки агента для linux-" + arch)
	}
	if wantSum {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = io.WriteString(w, sum+"  mrsmith-agent\n")
		return nil
	}
	f, err := os.Open(s.agentFS.path(arch))
	if err != nil {
		return err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return err
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", `attachment; filename="mrsmith-agent"`)
	http.ServeContent(newIdleWriter(w), r, "", fi.ModTime(), f)
	return nil
}

// requestBase is the address the client used to reach the panel, for
// links handed to agents. The host is checked strictly because it ends up
// in a shell script.
func (s *Server) requestBase(r *http.Request) (string, bool) {
	host := r.Host
	if host == "" || len(host) > 255 {
		return "", false
	}
	for _, c := range host {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.ContainsRune(".-:[]", c)) {
			return "", false
		}
	}
	scheme := "http"
	if s.isHTTPS(r) {
		scheme = "https"
	}
	return scheme + "://" + host, true
}

// agentBase is the panel address shown in install commands: the public
// URL when it is set, else the address of this request.
func (s *Server) agentBase(r *http.Request) string {
	if s.cfg.PublicURL != "" {
		return s.cfg.PublicURL
	}
	base, _ := s.requestBase(r)
	return base
}

func (s *Server) serveInstallScript(w http.ResponseWriter, r *http.Request) error {
	// The script talks back to the address it was fetched from: that one
	// is known to work from the node.
	base, ok := s.requestBase(r)
	if !ok {
		return apperr.Bad("неверный заголовок Host")
	}
	// A proxy that passes the name without its port (nginx: Host $host) would
	// send the node to another site of that server.
	if u, err := url.Parse(s.cfg.PublicURL); err == nil && u.Port() != "" && strings.EqualFold(u.Hostname(), r.Host) {
		base = s.cfg.PublicURL
	}
	w.Header().Set("Content-Type", "text/x-shellscript; charset=utf-8")
	_, _ = io.WriteString(w, strings.ReplaceAll(installScript, "__PANEL__", base))
	return nil
}

func (s *Server) agentEnroll(w http.ResponseWriter, r *http.Request) error {
	ip := s.clientIP(r)
	if wait := s.agents.Blocked(ip); wait > 0 {
		w.Header().Set("Retry-After", strconv.Itoa(int(wait.Seconds())+1))
		return apperr.New(http.StatusTooManyRequests, "слишком много неверных кодов, попробуйте позже")
	}
	var in nodeproto.EnrollRequest
	if err := decodeJSON(w, r, &in, 64<<10); err != nil {
		return err
	}
	res, err := s.nodes.Enroll(in.Code, in.Info, ip)
	if err != nil {
		if e, ok := apperr.As(err); ok && e.Status == http.StatusForbidden {
			s.agents.Fail(ip)
		}
		return err
	}
	s.agents.Success(ip)
	writeJSON(w, http.StatusOK, res)
	return nil
}

// agentNear proves to an agent on this server that it has found its panel. A
// request from outside or through a proxy gets no answer.
func (s *Server) agentNear(w http.ResponseWriter, r *http.Request) error {
	for _, h := range []string{"X-Forwarded-For", "X-Real-Ip", "Forwarded"} {
		if r.Header.Get(h) != "" {
			return nodes.ErrNotFound
		}
	}
	if a, err := netip.ParseAddr(s.clientIP(r)); err != nil || isPublic(a) {
		return nodes.ErrNotFound
	}
	var in nodeproto.NearRequest
	if err := decodeJSON(w, r, &in, 4<<10); err != nil {
		return err
	}
	proof, err := s.nodes.Near(in.Node, in.Nonce)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, nodeproto.NearResponse{Proof: proof})
	return nil
}

// agentAddress notes where the agent comes from: one that reports directly
// calls it through the public address.
func (s *Server) agentAddress(w http.ResponseWriter, r *http.Request) error {
	id, err := s.agentNode(r)
	if err != nil {
		return err
	}
	s.nodes.SeenFrom(id, s.clientIP(r))
	writeJSON(w, http.StatusOK, struct{}{})
	return nil
}

// agentNode returns the node whose agent token came with the request.
func (s *Server) agentNode(r *http.Request) (string, error) {
	token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok {
		return "", apperr.New(http.StatusUnauthorized, "нет токена агента")
	}
	return s.nodes.Authenticate(strings.TrimSpace(token))
}

// oneAtATime lets in one big request of a node at a time: a report takes up to
// 32 MB, and a node broken into could send hundreds side by side.
func (s *Server) oneAtATime(r *http.Request, key string) (done func(), err error) {
	v, _ := s.taking.LoadOrStore(key, make(chan struct{}, 1))
	ch := v.(chan struct{})
	select {
	case ch <- struct{}{}:
		return func() { <-ch }, nil
	case <-r.Context().Done():
		return nil, r.Context().Err()
	}
}

func (s *Server) agentSync(w http.ResponseWriter, r *http.Request) error {
	id, err := s.agentNode(r)
	if err != nil {
		return err
	}
	done, err := s.oneAtATime(r, id)
	if err != nil {
		return err
	}
	defer done()
	var in nodeproto.SyncRequest
	if err := decodeJSON(w, r, &in, 32<<20); err != nil {
		return err
	}
	res, err := s.nodes.Sync(id, in, s.clientIP(r))
	if err != nil {
		return err
	}
	if s.tm != nil {
		saved := func(what string, err error) {
			// A full disk is told once, in «Внимание», not with every report.
			if err != nil && !errors.Is(err, telemetry.ErrNoRoom) {
				s.log.Warn(what+" not saved", "node", id, "err", err)
			}
		}
		if len(in.Xray) > 0 {
			saved("xray summary", s.tm.AddXray(id, telemetry.CleanXray(in.Xray)))
		}
		if len(in.Out) > 0 {
			saved("outgoing connections", s.tm.AddOut(id, in.Out[:min(len(in.Out), 50)]))
		}
		if len(in.Torrent) > 0 {
			saved("torrent watch", s.tm.AddTorrents(id, in.Torrent))
		}
		if len(in.XrayErrors) > 0 {
			if len(in.XrayErrors) > 500 {
				in.XrayErrors = in.XrayErrors[:500]
			}
			saved("xray errors", s.tm.AddXrayErrors(id, in.XrayErrors))
		}
		if len(in.CrowdSec) > 0 || in.CrowdSecEmpty {
			saved("crowdsec decisions", s.tm.SetDecisions(id, in.CrowdSec))
		}
		if len(in.CrowdSecAlerts) > 0 {
			if len(in.CrowdSecAlerts) > 1000 {
				in.CrowdSecAlerts = in.CrowdSecAlerts[:1000]
			}
			saved("crowdsec alerts", s.tm.AddAlerts(id, in.CrowdSecAlerts))
		}
		if in.Guard != nil {
			saved("guard report", s.tm.SetGuard(id, in.Guard))
		}
		if n := len(in.Unbanned); n > 0 {
			if n > nodeproto.MaxUnban {
				in.Unbanned = in.Unbanned[:nodeproto.MaxUnban]
			}
			if err := s.tm.Unbanned(id, in.Unbanned); err != nil {
				s.log.Warn("unban not saved", "node", id, "err", err)
			}
		}
	}
	if s.guard != nil && in.Info.Mode == nodeproto.ModeManage {
		if s.nodes.Protected(id) {
			if sp, err := s.guardSpec(in.Info.Guard); err == nil {
				res.Guard = sp
			} else {
				s.log.Warn("protection spec not built", "err", err)
			}
		} else if g := in.Info.Guard; g != nil && g.Managed {
			res.Guard = &nodeproto.GuardSpec{Enabled: false}
		}
	}
	// An agent that knows nothing of the watch says nothing of it either.
	if in.Info.Torrent != nil {
		sp := &nodeproto.TorrentSpec{Mode: s.nodes.TorrentMode(id)}
		if sp.Mode == nodeproto.TorrentBlock {
			if !in.Info.Torrent.Block { // an agent before 1.2.3 can only count
				sp.Mode = nodeproto.TorrentWatch
			} else if sp.Ports, err = s.nodes.TorrentPorts(); err != nil {
				return err
			}
		}
		res.Torrent = sp
	}
	res.Certs = []nodeproto.CertSpec{}
	if s.certs != nil {
		if len(in.Certs) > 0 {
			name := id
			if v, err := s.nodes.Get(id); err == nil {
				name = v.Name
			}
			if len(in.Certs) > 200 {
				in.Certs = in.Certs[:200]
			}
			s.certs.Report(id, name, in.Certs)
		}
		if res.Certs, err = s.certs.ForNode(id); err != nil {
			return err
		}
	}
	writeJSON(w, http.StatusOK, res)
	return nil
}

// agentWait holds the agent's request until the panel wants something.
func (s *Server) agentWait(w http.ResponseWriter, r *http.Request) error {
	id, err := s.agentNode(r)
	if err != nil {
		return err
	}
	var in nodeproto.WaitRequest
	if err := decodeJSON(w, r, &in, 4<<10); err != nil {
		return err
	}
	res, err := s.nodes.Wait(r.Context(), id, in)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, res)
	return nil
}

func (s *Server) agentLive(w http.ResponseWriter, r *http.Request) error {
	id, err := s.agentNode(r)
	if err != nil {
		return err
	}
	var in nodeproto.LiveReport
	if err := decodeJSON(w, r, &in, 1<<20); err != nil {
		return err
	}
	more, err := s.nodes.AddLive(id, in.Samples)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, nodeproto.LiveResponse{More: more})
	return nil
}

func (s *Server) agentAnswer(w http.ResponseWriter, r *http.Request) error {
	id, err := s.agentNode(r)
	if err != nil {
		return err
	}
	done, err := s.oneAtATime(r, "answer/"+id)
	if err != nil {
		return err
	}
	defer done()
	var in nodeproto.Answer
	if err := decodeJSON(w, r, &in, 8<<20); err != nil {
		return err
	}
	s.nodes.Answer(id, in)
	writeJSON(w, http.StatusOK, struct{}{})
	return nil
}

// agentCert hands a node the files of a certificate assigned to it.
func (s *Server) agentCert(w http.ResponseWriter, r *http.Request) error {
	id, err := s.agentNode(r)
	if err != nil {
		return err
	}
	if s.certs == nil {
		return apperr.NotFound("сертификатов нет")
	}
	var in nodeproto.CertRequest
	if err := decodeJSON(w, r, &in, 4<<10); err != nil {
		return err
	}
	b, err := s.certs.Bundle(id, in.ID)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, b)
	return nil
}
