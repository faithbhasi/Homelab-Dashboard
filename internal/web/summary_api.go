package web

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/faithbhasi/homelab-dashboard/internal/runner"
)

// A read-only JSON summary for Home Assistant (a REST sensor) and the like. It has its own token, separate from
// every sign-in: the token can only read /api/summary, which holds counts and system names, no addresses,
// credentials or update lists. Only a hash of the token is stored, so it is shown once, when it is made.

const (
	settingSummarySHA = "summary_token_sha"
	settingSummaryAt  = "summary_token_at"
)

func (s *Server) registerSummaryRoutes() {
	s.mux.HandleFunc("GET /api/summary", s.summary)
	s.mux.HandleFunc("POST /settings/summary-token", s.protected(s.summaryTokenMake))
	s.mux.HandleFunc("POST /settings/summary-token/revoke", s.protected(s.summaryTokenRevoke))
}

func hashToken(t string) string {
	h := sha256.Sum256([]byte(t))
	return hex.EncodeToString(h[:])
}

func (s *Server) summary(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	ip := s.clientIP(r)
	if err := s.byIP.Allow("summary:" + ip); err != nil {
		http.Error(w, err.Error(), http.StatusTooManyRequests)
		return
	}
	want := s.Store.Setting(settingSummarySHA, "")
	tok, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if want == "" || !ok || subtle.ConstantTimeCompare([]byte(hashToken(strings.TrimSpace(tok))), []byte(want)) != 1 {
		if want != "" {
			s.byIP.Fail("summary:" + ip)
		}
		w.Header().Set("WWW-Authenticate", `Bearer realm="lighthouse"`)
		http.Error(w, "A summary token is needed. Make one in Settings, Alerts.", http.StatusUnauthorized)
		return
	}
	cs, _ := s.cards()
	type sys struct {
		Name    string     `json:"name"`
		Kind    string     `json:"kind"`
		Status  string     `json:"status"`
		Pending int        `json:"pending"`
		Checked *time.Time `json:"checked,omitempty"`
	}
	out := struct {
		Version  string    `json:"version"`
		Time     time.Time `json:"time"`
		Status   string    `json:"status"` // ok, updates or failed
		Watched  int       `json:"systems_watched"`
		Pending  int       `json:"updates_pending"`
		Failing  int       `json:"checks_failing"`
		Busy     bool      `json:"busy"`
		Systems  []sys     `json:"systems"`
		NextScan time.Time `json:"next_check"`
	}{Version: s.Version, Time: time.Now().UTC(), Status: "ok", Busy: s.busy(), Systems: []sys{}}
	for _, c := range cs {
		if c.Hidden {
			continue
		}
		x := sys{Name: c.T.Name, Kind: c.T.Kind, Status: c.Status, Pending: c.Pending}
		if c.R != nil && !c.R.Checked.IsZero() {
			t := c.R.Checked.UTC()
			x.Checked = &t
		}
		out.Watched++
		out.Pending += c.Pending
		if c.Status == "failed" {
			out.Failing++
		}
		out.Systems = append(out.Systems, x)
	}
	switch {
	case out.Failing > 0:
		out.Status = "failed"
	case out.Pending > 0:
		out.Status = "updates"
	}
	out.NextScan = runner.NextRun(time.Now(), s.Store.Setting("scan_time", "00:00"))
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	json.NewEncoder(w).Encode(out)
}

// summaryTokenMake makes a new token, replacing any earlier one. It is a standing credential, so it asks for the
// password and a fresh code like the other credentials do. The token is shown once, on the answer.
func (s *Server) summaryTokenMake(w http.ResponseWriter, r *http.Request, ses *Sess) {
	if code, msg := s.guardStrict(r, ses, "summary-token"); code != 0 {
		s.renderAlertsX(w, r, ses, "", msg, code, nil)
		return
	}
	b := make([]byte, 32)
	rand.Read(b)
	tok := "lhs_" + base64.RawURLEncoding.EncodeToString(b)
	s.Store.SetSetting(settingSummarySHA, hashToken(tok))
	s.Store.SetSetting(settingSummaryAt, time.Now().Format(time.RFC3339))
	s.Store.Audit(s.actor(ses), "summary-token-made", "read-only JSON summary token")
	s.renderAlertsX(w, r, ses, "Token made. Copy it now: it is shown once and only a hash is kept.", "", 200, map[string]any{"NewToken": tok})
}

func (s *Server) summaryTokenRevoke(w http.ResponseWriter, r *http.Request, ses *Sess) {
	if code, msg := s.act(r, ses); code != 0 {
		s.renderAlertsX(w, r, ses, "", msg, code, nil)
		return
	}
	s.Store.SetSetting(settingSummarySHA, "")
	s.Store.SetSetting(settingSummaryAt, "")
	s.Store.Audit(s.actor(ses), "summary-token-revoked", "read-only JSON summary token")
	s.renderAlertsX(w, r, ses, "Token revoked. Anything using it now gets 401.", "", 200, nil)
}
