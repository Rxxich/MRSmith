package server

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"math/rand/v2"
	"net/http"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"time"

	"mrsmith/internal/apperr"
	"mrsmith/internal/certs"
	"mrsmith/internal/nodeproto"
	"mrsmith/internal/nodes"
)

// templateList caches the site templates of nodeproto.TemplateRepo.
var templateList struct {
	sync.Mutex
	names []string
	at    time.Time
	err   string
}

// fallbackTemplates are used when GitHub does not answer (as in remnanode-tools).
var fallbackTemplates = []string{"screenwire-digest", "vibrai-photo-editor", "esports-stream-template"}

// templates lists the folders of the template repository, cached for an hour.
func (s *Server) templates(r *http.Request) ([]string, string) {
	templateList.Lock()
	defer templateList.Unlock()
	if time.Since(templateList.at) < time.Hour && templateList.names != nil {
		return templateList.names, templateList.err
	}
	names, err := func() ([]string, error) {
		st, err := s.fetch.Open(r.Context(), "https://api.github.com/repos/"+nodeproto.TemplateRepo+"/contents/?ref=main", "application/vnd.github+json")
		if err != nil {
			return nil, err
		}
		defer st.Body.Close()
		var items []struct {
			Name string `json:"name"`
			Type string `json:"type"`
		}
		if err := json.NewDecoder(io.LimitReader(st.Body, 4<<20)).Decode(&items); err != nil {
			return nil, err
		}
		var out []string
		for _, it := range items {
			if it.Type != "dir" || strings.HasPrefix(it.Name, ".") || slices.Contains([]string{"previews", "assets", "docs"}, it.Name) {
				continue
			}
			if nodeproto.TemplateRe.MatchString(it.Name) {
				out = append(out, it.Name)
			}
		}
		if len(out) == 0 {
			return nil, errors.New("в репозитории нет шаблонов")
		}
		return out, nil
	}()
	templateList.at = time.Now()
	if err != nil {
		templateList.names, templateList.err = fallbackTemplates, "список шаблонов с GitHub не получен, показан встроенный: "+err.Error()
		templateList.at = time.Now().Add(-50 * time.Minute) // ask again in ten minutes
	} else {
		templateList.names, templateList.err = names, ""
	}
	return templateList.names, templateList.err
}

// releaseLists caches the releases of the repositories the wizard offers.
var releaseLists struct {
	sync.Mutex
	of map[string]releaseList
}

type releaseList struct {
	tags []string
	at   time.Time
}

// releases lists the latest releases of a repository, newest first, cached
// for an hour. Empty when GitHub does not answer: the form then takes a tag.
func (s *Server) releases(ctx context.Context, repo string) []string {
	releaseLists.Lock()
	have := releaseLists.of[repo]
	releaseLists.Unlock()
	if time.Since(have.at) < time.Hour {
		return have.tags
	}
	have.at = time.Now().Add(-50 * time.Minute) // after a failure ask again in ten minutes
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 20*time.Second)
	defer cancel()
	if st, err := s.fetch.Open(ctx, "https://api.github.com/repos/"+repo+"/releases?per_page=30", "application/vnd.github+json"); err != nil {
		s.log.Warn("releases not listed", "repo", repo, "err", err)
	} else {
		var items []struct {
			Tag        string `json:"tag_name"`
			Draft      bool   `json:"draft"`
			Prerelease bool   `json:"prerelease"`
		}
		err := json.NewDecoder(io.LimitReader(st.Body, 16<<20)).Decode(&items)
		st.Body.Close()
		if err != nil {
			s.log.Warn("releases not listed", "repo", repo, "err", err)
		} else {
			have = releaseList{tags: []string{}, at: time.Now()}
			for _, it := range items {
				if !it.Draft && !it.Prerelease && nodeproto.CoreTagRe.MatchString(it.Tag) {
					have.tags = append(have.tags, it.Tag)
				}
			}
		}
	}
	releaseLists.Lock()
	defer releaseLists.Unlock()
	if releaseLists.of == nil {
		releaseLists.of = map[string]releaseList{}
	}
	releaseLists.of[repo] = have
	return have.tags
}

type installCert struct {
	ID       string    `json:"id"`
	Name     string    `json:"name"`
	Domains  []string  `json:"domains"`
	NotAfter time.Time `json:"notAfter"`
	Staging  bool      `json:"staging,omitempty"`
}

// handleInstallOptions gives the install wizard its choices.
func (s *Server) handleInstallOptions(w http.ResponseWriter, r *http.Request) error {
	id := r.PathValue("id")
	v, err := s.nodes.Get(id)
	if err != nil {
		return err
	}
	st, err := s.nodes.Settings()
	if err != nil {
		return err
	}
	list := []installCert{}
	if s.certs != nil {
		all, err := s.certs.List()
		if err != nil {
			return err
		}
		for _, c := range all {
			if c.Issued != nil && c.Issued.NotAfter.After(time.Now()) {
				list = append(list, installCert{ID: c.ID, Name: c.Name, Domains: c.Issued.Domains, NotAfter: c.Issued.NotAfter, Staging: c.Issued.Staging})
			}
		}
	}
	// Side by side: a GitHub that does not answer is waited for once.
	var coreTags, legizTags []string
	var wg sync.WaitGroup
	wg.Go(func() { coreTags = s.releases(r.Context(), nodeproto.CoreRepo) })
	wg.Go(func() { legizTags = s.releases(r.Context(), nodeproto.LegizRepo) })
	tpl, tplErr := s.templates(r)
	wg.Wait()
	nodePort := st.NodePort
	if nodePort == 0 {
		nodePort = nodeproto.DefaultNodePort
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"images": []map[string]any{
			{"id": "", "image": nodeproto.NodeImage, "versions": nodeproto.NodeVersions},
			{"id": nodeproto.ImageLegiz, "image": nodeproto.LegizImage, "versions": append([]string{"latest"}, legizTags...)},
		},
		"coreTags": append([]string{}, coreTags...), "services": nodeproto.StubServices, "templates": tpl, "templatesError": tplErr,
		"stealthNames": nodeproto.StealthNames, "certs": list,
		"settings": map[string]any{"secretKeySet": st.SecretKeySet, "panelIps": st.PanelIPs, "nodePort": nodePort},
		"defaults": map[string]any{
			"xhttpPath": nodeproto.DefaultXHTTPPath, "grpcPath": nodeproto.DefaultGRPCPath,
			"appPort": nodeproto.DefaultAppPort, "logDays": nodeproto.DefaultLogDays,
		},
		"repos":  map[string]string{"core": nodeproto.CoreRepo, "templates": nodeproto.TemplateRepo, "legiz": nodeproto.LegizRepo},
		"mode":   v.Info.Mode,
		"online": v.Online,
	})
	return nil
}

// installInput is the wizard's answer; Template "random" picks one.
type installInput struct {
	nodeproto.InstallSpec
	PanelIPsText string `json:"panelIpsText"`
}

// cleanInstall checks the wizard's answer and fills in the defaults.
func (s *Server) cleanInstall(r *http.Request, in installInput) (*nodeproto.InstallSpec, error) {
	sp := in.InstallSpec
	sp.SecretKey = ""
	sp.Domain = strings.ToLower(strings.TrimSuffix(strings.TrimSpace(sp.Domain), "."))
	if !nodeproto.DomainRe.MatchString(sp.Domain) {
		return nil, apperr.Bad("введите домен ноды, например de.example.com")
	}
	if s.certs == nil {
		return nil, apperr.Bad("сертификаты недоступны")
	}
	c, err := s.certs.Get(sp.CertID)
	if err != nil {
		return nil, apperr.Bad("выберите сертификат")
	}
	if c.Issued == nil || !c.Issued.NotAfter.After(time.Now()) {
		return nil, apperr.Bad("сертификат «%s» ещё не выпущен или истёк", c.Name)
	}
	if !certs.Covers(c.Issued.Domains, sp.Domain) {
		return nil, apperr.Bad("сертификат «%s» не подходит к %s: в нём %s", c.Name, sp.Domain, strings.Join(c.Issued.Domains, ", "))
	}
	if nodeproto.NodeImageOf(sp.Image) == "" {
		return nil, apperr.Bad("выберите образ ноды")
	}
	if sp.Image == nodeproto.ImageLegiz {
		sp.Core = false // it has the fork inside
	}
	sp.Version = strings.TrimSpace(sp.Version)
	if sp.Version == "" {
		sp.Version = "latest"
	}
	if !nodeproto.VersionRe.MatchString(sp.Version) {
		return nil, apperr.Bad("версия образа: латиница, цифры, точка, - и _")
	}
	if sp.NodePort == 0 {
		sp.NodePort = nodeproto.DefaultNodePort
	}
	if sp.NodePort < 1 || sp.NodePort > 65535 || sp.NodePort == 80 || sp.NodePort == 443 {
		return nil, apperr.Bad("порт ноды: от 1 до 65535, не 80 и не 443")
	}
	if sp.Stealth {
		sp.BaseName = strings.TrimSpace(sp.BaseName)
		if !nodeproto.BaseNameRe.MatchString(sp.BaseName) || sp.BaseName == "remnanode" {
			return nil, apperr.Bad("базовое имя: строчные латинские буквы, цифры и дефис, 2–31 знак, не remnanode")
		}
	} else {
		sp.BaseName = ""
	}
	switch sp.Stub {
	case nodeproto.StubNone:
		sp.Template, sp.Service, sp.AppPort, sp.Uniquify = "", "", 0, false
	case nodeproto.StubStatic:
		sp.Service, sp.AppPort = "", 0
		if sp.Template == "" || sp.Template == "random" {
			names, _ := s.templates(r)
			sp.Template = names[rand.IntN(len(names))]
		}
		if !nodeproto.TemplateRe.MatchString(sp.Template) {
			return nil, apperr.Bad("выберите шаблон заглушки")
		}
	case nodeproto.StubApp:
		sp.Template, sp.Uniquify = "", false
		if sp.Service == "" || sp.Service == "random" {
			sp.Service = nodeproto.StubServices[rand.IntN(len(nodeproto.StubServices))].Name
		}
		if _, ok := nodeproto.FindService(sp.Service); !ok {
			return nil, apperr.Bad("выберите сервис заглушки")
		}
		if sp.AppPort == 0 {
			sp.AppPort = nodeproto.DefaultAppPort
		}
		if sp.AppPort < 1 || sp.AppPort > 65535 || sp.AppPort == 80 || sp.AppPort == 443 || sp.AppPort == sp.NodePort {
			return nil, apperr.Bad("локальный порт сервиса: от 1 до 65535, не 80, 443 и не порт ноды")
		}
	default:
		return nil, apperr.Bad("выберите заглушку")
	}
	sp.XHTTPPath, sp.GRPCPath = strings.TrimSpace(sp.XHTTPPath), strings.TrimSpace(sp.GRPCPath)
	if sp.XHTTPPath == "" {
		sp.XHTTPPath = nodeproto.DefaultXHTTPPath
	}
	if sp.GRPCPath == "" {
		sp.GRPCPath = nodeproto.DefaultGRPCPath
	}
	if !strings.HasPrefix(sp.XHTTPPath, "/") {
		sp.XHTTPPath = "/" + sp.XHTTPPath
	}
	if !strings.HasSuffix(sp.XHTTPPath, "/") {
		sp.XHTTPPath += "/"
	}
	if !strings.HasPrefix(sp.GRPCPath, "/") {
		sp.GRPCPath = "/" + sp.GRPCPath
	}
	if !nodeproto.URLPathRe.MatchString(sp.XHTTPPath) || !nodeproto.URLPathRe.MatchString(sp.GRPCPath) || sp.XHTTPPath == sp.GRPCPath {
		return nil, apperr.Bad("пути XHTTP и gRPC: латиница, цифры, . _ ~ / -, и они не должны совпадать")
	}
	sp.CoreTag = strings.TrimSpace(sp.CoreTag)
	if !sp.Core {
		sp.CoreTag = ""
	}
	if sp.CoreTag != "" && !nodeproto.CoreTagRe.MatchString(sp.CoreTag) {
		return nil, apperr.Bad("тег ядра, например v26.7.29")
	}
	if !sp.Logs {
		sp.LogDays = 0
	} else if sp.LogDays == 0 {
		sp.LogDays = nodeproto.DefaultLogDays
	}
	if sp.Logs && (sp.LogDays < 1 || sp.LogDays > 3650) {
		return nil, apperr.Bad("хранить логи: от 1 до 3650 дней")
	}
	sp.PanelIPs = nil
	if sp.Firewall {
		for f := range strings.FieldsFuncSeq(in.PanelIPsText, func(r rune) bool { return r == ',' || r == ' ' || r == '\n' || r == ';' }) {
			if a, err := netip.ParseAddr(f); err == nil {
				sp.PanelIPs = append(sp.PanelIPs, a.Unmap().String())
			} else if p, err := netip.ParsePrefix(f); err == nil {
				sp.PanelIPs = append(sp.PanelIPs, p.Masked().String())
			} else {
				return nil, apperr.Bad("IP панели %q: не адрес и не сеть", f)
			}
		}
		if len(sp.PanelIPs) > 20 {
			return nil, apperr.Bad("не больше 20 адресов панели")
		}
	}
	return &sp, nil
}

func (s *Server) handleCreateJob(w http.ResponseWriter, r *http.Request) error {
	id := r.PathValue("id")
	v, err := s.nodes.Get(id)
	if err != nil {
		return err
	}
	var in struct {
		Kind     string        `json:"kind"`
		Install  *installInput `json:"install"`
		CrowdSec *struct {
			Scope  string `json:"scope"`
			Enroll string `json:"enroll"`
		} `json:"crowdsec"`
		Optimize *nodeproto.OptimizeSpec `json:"optimize"`
		Probe    *nodeproto.ProbeSpec    `json:"probe"`
		SSH      *nodeproto.SSHSpec      `json:"ssh"`
		Updates  *nodeproto.UpdatesSpec  `json:"updates"`
		Cleanup  *nodeproto.CleanupSpec  `json:"cleanup"`
		IPv6     *nodeproto.IPv6Spec     `json:"ipv6"`
		Packages *nodeproto.PackagesSpec `json:"packages"`
		Core     *nodeproto.CoreSpec     `json:"core"`
		Images   *nodeproto.ImagesSpec   `json:"images"`
	}
	if err := decodeJSON(w, r, &in, 64<<10); err != nil {
		return err
	}
	if !v.Online {
		return apperr.Bad("нода не на связи: агент заберёт задание, только когда подключится")
	}
	if in.Kind == nodeproto.JobAgent {
		arch := v.Info.Arch
		if sum, _ := s.agentFS.checksum(arch); sum == "" {
			return apperr.Bad("у панели нет сборки агента для linux-%s", arch)
		}
	}
	var spec *nodeproto.InstallSpec
	if in.Kind == nodeproto.JobInstall {
		if in.Install == nil {
			return apperr.Bad("нет параметров установки")
		}
		if spec, err = s.cleanInstall(r, *in.Install); err != nil {
			return err
		}
	}
	var cs *nodeproto.CrowdSecSpec
	if in.Kind == nodeproto.JobCrowdSec && in.CrowdSec != nil {
		// Never banned: the protection whitelist and the Remnawave panel.
		cs = &nodeproto.CrowdSecSpec{Scope: in.CrowdSec.Scope, Enroll: strings.TrimSpace(in.CrowdSec.Enroll)}
		if s.guard != nil {
			cs.Whitelist = append(cs.Whitelist, s.guard.Settings().Whitelist...)
		}
		if st, err := s.nodes.Settings(); err == nil {
			cs.Whitelist = append(cs.Whitelist, st.PanelIPs...)
		}
	}
	job, err := s.nodes.CreateJob(id, nodes.JobRequest{Kind: in.Kind, Install: spec, CrowdSec: cs, Optimize: in.Optimize, Probe: in.Probe, SSH: in.SSH, Updates: in.Updates, Cleanup: in.Cleanup, IPv6: in.IPv6, Packages: in.Packages, Core: in.Core, Images: in.Images})
	if err != nil {
		return err
	}
	// The node's nginx gets this certificate from now on, renewals too.
	if spec != nil {
		if err := s.certs.Assign(spec.CertID, id, "remnanode"); err != nil {
			s.log.Warn("certificate not assigned to the new node", "node", id, "err", err)
		}
	}
	writeJSON(w, http.StatusOK, job)
	return nil
}

func (s *Server) handleJobs(w http.ResponseWriter, r *http.Request) error {
	list, err := s.nodes.Jobs(r.PathValue("id"))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"jobs": list})
	return nil
}

func (s *Server) handleJob(w http.ResponseWriter, r *http.Request) error {
	j, err := s.nodes.Job(r.PathValue("id"), r.PathValue("job"))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, j)
	return nil
}
