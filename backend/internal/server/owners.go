package server

import (
	"net/netip"
	"net/url"

	"mrsmith/internal/downloads"
	"mrsmith/internal/nodes"
	"mrsmith/internal/telemetry"
)

// DownloadOwners tells whose the requests for published files were, by the
// Xray logs of the nodes. publicURL is the panel's own address, for requests
// that did not keep the name they were sent to.
func DownloadOwners(tm *telemetry.Store, ns *nodes.Service, publicURL string) func([]downloads.Hit) ([]downloads.Owner, error) {
	home := ""
	if u, err := url.Parse(publicURL); err == nil {
		home = telemetry.HostOnly(u.Host)
	}
	return func(hits []downloads.Hit) ([]downloads.Owner, error) {
		list, err := ns.List()
		if err != nil {
			return nil, err
		}
		ids, of := make([]string, 0, len(list)), map[string]string{}
		for _, v := range list {
			ids = append(ids, v.ID)
			for _, a := range append(append([]string{}, v.Info.Addrs...), v.IP) {
				if ip, ok := publicAddr(a); ok {
					of[ip] = v.ID
				}
			}
		}
		ask := make([]telemetry.Asked, len(hits))
		for i, h := range hits {
			ask[i] = telemetry.Asked{At: h.Time, Host: h.Host}
			if ip, ok := publicAddr(h.IP); ok { // a local one is a proxy's, not a client's
				ask[i].IP, ask[i].Node = ip, of[ip]
			}
			if h.Host == "" {
				ask[i].Host = home
			}
		}
		who, err := tm.Askers(ask, ids)
		if err != nil {
			return nil, err
		}
		out := make([]downloads.Owner, len(hits))
		for i, a := range who {
			out[i] = downloads.Owner{Users: a.Users, Node: ask[i].Node, From: a.IP}
		}
		return out, nil
	}
}

func publicAddr(s string) (string, bool) {
	ip, err := netip.ParseAddr(s)
	if err != nil {
		return "", false
	}
	ip = ip.Unmap().WithZone("")
	return ip.String(), ip.IsGlobalUnicast() && !ip.IsPrivate()
}
