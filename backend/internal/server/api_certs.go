package server

import (
	"net/http"

	"mrsmith/internal/apperr"
	"mrsmith/internal/certs"
)

func (s *Server) certsOn() error {
	if s.certs == nil {
		return apperr.NotFound("сертификаты выключены")
	}
	return nil
}

// handleCerts returns everything the certificates page shows.
func (s *Server) handleCerts(w http.ResponseWriter, r *http.Request) error {
	if err := s.certsOn(); err != nil {
		return err
	}
	list, err := s.certs.List()
	if err != nil {
		return err
	}
	accounts, err := s.certs.Accounts()
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"certs":     list,
		"accounts":  accounts,
		"providers": s.certs.Providers(),
		"settings":  s.certs.Settings(),
		"customCA":  s.cfg.ACMEDirectory != "",
	})
	return nil
}

func (s *Server) handleCreateCert(w http.ResponseWriter, r *http.Request) error {
	if err := s.certsOn(); err != nil {
		return err
	}
	var in certs.CertInput
	if err := decodeJSON(w, r, &in, 64<<10); err != nil {
		return err
	}
	v, err := s.certs.Create(in)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusCreated, v)
	return nil
}

func (s *Server) handleCert(w http.ResponseWriter, r *http.Request) error {
	if err := s.certsOn(); err != nil {
		return err
	}
	v, err := s.certs.Get(r.PathValue("id"))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, v)
	return nil
}

func (s *Server) handleUpdateCert(w http.ResponseWriter, r *http.Request) error {
	if err := s.certsOn(); err != nil {
		return err
	}
	var in certs.CertInput
	if err := decodeJSON(w, r, &in, 64<<10); err != nil {
		return err
	}
	v, err := s.certs.Update(r.PathValue("id"), in)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, v)
	return nil
}

func (s *Server) handleDeleteCert(w http.ResponseWriter, r *http.Request) error {
	if err := s.certsOn(); err != nil {
		return err
	}
	if err := s.certs.Delete(r.PathValue("id")); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *Server) handleRenewCert(w http.ResponseWriter, r *http.Request) error {
	if err := s.certsOn(); err != nil {
		return err
	}
	v, err := s.certs.Renew(r.PathValue("id"))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, v)
	return nil
}

// handleCertFile lets the admin download the chain or the key.
func (s *Server) handleCertFile(w http.ResponseWriter, r *http.Request) error {
	if err := s.certsOn(); err != nil {
		return err
	}
	chain, key, name, err := s.certs.Files(r.PathValue("id"))
	if err != nil {
		return err
	}
	var body []byte
	switch r.PathValue("file") {
	case "fullchain.pem":
		body = chain
	case "privkey.pem":
		body = key
		s.log.Info("certificate key downloaded", "cert", name, "ip", s.clientIP(r))
	default:
		return apperr.NotFound("нет такого файла")
	}
	w.Header().Set("Content-Type", "application/x-pem-file")
	w.Header().Set("Content-Disposition", `attachment; filename="`+name+"-"+r.PathValue("file")+`"`)
	_, _ = w.Write(body)
	return nil
}

func (s *Server) handleCertSettings(w http.ResponseWriter, r *http.Request) error {
	if err := s.certsOn(); err != nil {
		return err
	}
	var in certs.Settings
	if err := decodeJSON(w, r, &in, 4<<10); err != nil {
		return err
	}
	st, err := s.certs.SetSettings(in)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, st)
	return nil
}

func (s *Server) handleCreateDNSAccount(w http.ResponseWriter, r *http.Request) error {
	if err := s.certsOn(); err != nil {
		return err
	}
	var in certs.AccountInput
	if err := decodeJSON(w, r, &in, 64<<10); err != nil {
		return err
	}
	v, err := s.certs.CreateAccount(in)
	if err != nil {
		return err
	}
	s.log.Info("dns account added", "provider", v.Provider, "name", v.Name)
	writeJSON(w, http.StatusCreated, v)
	return nil
}

func (s *Server) handleDeleteDNSAccount(w http.ResponseWriter, r *http.Request) error {
	if err := s.certsOn(); err != nil {
		return err
	}
	if err := s.certs.DeleteAccount(r.PathValue("id")); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}
