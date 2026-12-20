package web

import (
	"regexp"
	"sort"
	"strings"

	"github.com/faithbhasi/homelab-dashboard/internal/checks"
	"github.com/faithbhasi/homelab-dashboard/internal/secrets"
	"github.com/faithbhasi/homelab-dashboard/internal/store"
)

// Registry logins let digest checks reach private images (GHCR, Docker Hub) instead of failing with
// DENIED or UNAUTHORIZED. They are stored sealed (AES-GCM, bound to their name) and are only ever
// sent to the registry they belong to. Nothing is stored unless a person adds one here.

const registryPrefix = "registry:"

var registryHostRe = regexp.MustCompile(`^[a-z0-9]([a-z0-9.-]*[a-z0-9])?(:[0-9]{1,5})?$`)

func registryKey(host string) string { return registryPrefix + host }

// registryLogin opens the stored login of one registry.
func (s *Server) registryLogin(host string) (user, secret string, ok bool) {
	sealed := s.Store.Cred(registryKey(host))
	if sealed == "" {
		return "", "", false
	}
	b, err := s.Box.Open(sealed, store.CredAAD(registryKey(host)))
	if err != nil {
		return "", "", false
	}
	defer secrets.Zero(b)
	u, p, found := strings.Cut(string(b), "\x00")
	if !found || u == "" {
		return "", "", false
	}
	return u, p, true
}

// installRegistryAuth tells the checks package where to find registry logins.
func (s *Server) installRegistryAuth() { checks.RegistryAuth = s.registryLogin }

type registryRow struct{ Host, User string }

// registryRows lists the registries that have a login, without the secrets.
func (s *Server) registryRows() []registryRow {
	var out []registryRow
	for k := range s.Store.CredKeys(registryPrefix) {
		if h, ok := strings.CutPrefix(k, registryPrefix); ok {
			u, _, _ := s.registryLogin(h)
			out = append(out, registryRow{h, u})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Host < out[j].Host })
	return out
}

func normaliseRegistry(h string) string {
	h = strings.ToLower(strings.TrimSpace(h))
	h = strings.TrimPrefix(strings.TrimPrefix(h, "https://"), "http://")
	h = strings.TrimSuffix(h, "/")
	if h == "index.docker.io" || h == "registry-1.docker.io" || h == "hub.docker.com" {
		h = "docker.io"
	}
	return h
}
