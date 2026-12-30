// Package web is the dashboard: server-rendered HTML, no JavaScript framework,
// no external assets, strict Content-Security-Policy.
package web

import (
	"context"
	"embed"
	"fmt"
	"html/template"
	"io/fs"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/faithbhasi/homelab-dashboard/internal/auth"
	"github.com/faithbhasi/homelab-dashboard/internal/runner"
	"github.com/faithbhasi/homelab-dashboard/internal/sched"
	"github.com/faithbhasi/homelab-dashboard/internal/secrets"
	"github.com/faithbhasi/homelab-dashboard/internal/store"
)

//go:embed templates/*.html static/*
var assets embed.FS

type Server struct {
	Restart func() // set by main: starts Lighthouse again, used after a restore; nil asks the person to do it
	Store   *store.Store
	Box     *secrets.Box
	Runner  *runner.Runner
	Vault   *secrets.Vault
	Sched   *sched.Scheduler
	Version string
	// Secure marks cookies Secure (and uses the __Host- prefix). Set it when served over HTTPS.
	Secure bool
	// TrustProxy reads the client address from the last entry of X-Forwarded-For (only behind your own
	// reverse proxy, which must append the address it saw).
	TrustProxy bool
	// DataDir is where the database and the daily snapshots live.
	DataDir string

	pages       map[string]*template.Template
	alertq      chan string  // messages for the alert channels, see queueAlert
	alertMissed atomic.Int64 // events that found the queue full
	mux         *http.ServeMux
	byIP        *auth.Limiter
	byUser      *auth.Limiter
	guessMu     sync.Mutex    // see guess
	acts        *auth.Limiter // counts normal actions, which need no password
	setupMu     sync.Mutex
	appsMu      sync.Mutex // held from reading the list of apps to writing it back
	secondMu    sync.Mutex // serialises spending of second-check codes
	setupCode   string

	// optional features, wired by main
	Patch *PatchUI

	rescan rescanState // systems waiting for a re-check after a change
	Push   Pusher
	OIDC   OIDCLogin
}

// Pusher is the Home Assistant push sign-in (see internal/hapush). Nil = off.
type Pusher interface {
	Enabled() bool
	Start(ctx context.Context, user string) (challenge string, err error)
	Poll(ctx context.Context, challenge string) (state string) // "pending", "approved", "denied", "expired"
	Number(challenge string) string
}

// OIDCLogin is optional single sign-on. Nil = off.
type OIDCLogin interface {
	Enabled() bool
	StartURL(w http.ResponseWriter, r *http.Request) (string, error)
	StartReauth(w http.ResponseWriter, r *http.Request) (string, error)
	Reauth(r *http.Request) bool
	Finish(w http.ResponseWriter, r *http.Request) (subject string, err error)
}

func New(st *store.Store, box *secrets.Box, rn *runner.Runner, v *secrets.Vault, version string) (*Server, error) {
	s := &Server{Store: st, Box: box, Runner: rn, Vault: v, Version: version, Sched: sched.New(st, box, v),
		byIP:   auth.NewLimiter(8, 15*time.Minute, 15*time.Minute),
		byUser: auth.NewLimiter(10, 15*time.Minute, 5*time.Minute),
		acts:   auth.NewLimiter(120, time.Minute, time.Minute),
		mux:    http.NewServeMux(), pages: map[string]*template.Template{}}
	s.installRescan()
	funcs := template.FuncMap{
		"bytes": fmtBytes, "pct": fmtPct, "ago": fmtAgo, "since": fmtSince, "uptime": fmtUptime,
		"barClass": barClass, "width": barWidth, "title": strings.Title, "widgetName": func(key string) string { d, _ := widgetDef(key); return orStr(d.Label, key) }, "join": strings.Join, "hasPrefix": strings.HasPrefix, "timePick": timePick, "dateTimePick": dateTimePick,
		"splitEvery": func(v string) (e struct{ N, Unit string }) {
			if on, n, u := splitEvery(v); on {
				e.N, e.Unit = strconv.Itoa(n), u
			}
			return
		},
		"hcd": hcd, "canReboot": canReboot, "orStr": orStr, "uid": uid, "sq": sq, "pair": func(r, p any) map[string]any { return map[string]any{"R": r, "P": p} }, "day": func(t time.Time) string { return t.Format("2 Jan 2006") }, "share": func(a, b int64) int64 { return a * 100 / b }, "lp": func(l, p any) map[string]any { return map[string]any{"L": l, "P": p} }, "plural": plural, "add1": func(i int) int { return i + 1 }, "sub": func(a, b int) int { return a - b }, "noteTone": noteTone, "noun": noun, "tileOf": tileOf, "logoCtl": logoCtl, "needCode": s.needCode, "maybeCode": s.maybeCode, "alwaysCode": s.alwaysCode, "taskCode": s.taskCode, "asks": s.asksAny, "codeOpt": func(c codeAsk) codeAsk { c.Req = false; return c },
	}
	entries, err := fs.Glob(assets, "templates/*.html")
	if err != nil {
		return nil, err
	}
	for _, e := range entries {
		name := strings.TrimSuffix(strings.TrimPrefix(e, "templates/"), ".html")
		if name == "layout" || name == "syslist" || name == "logincards" || name == "editforms" { // shared by every page
			continue
		}
		t, err := template.New("").Funcs(funcs).ParseFS(assets, "templates/layout.html", "templates/syslist.html", "templates/logincards.html", "templates/editforms.html", e)
		if err != nil {
			return nil, fmt.Errorf("template %s: %w", name, err)
		}
		s.pages[name] = t
	}
	st.OnForget = s.forgotten
	st.Sign = box.Sign
	s.alertq = make(chan string, 100)
	st.OnAudit = s.queueAlert
	// people upgrading are told once that the switches exist and that idle sessions now end
	if st.CountUsers() > 0 && st.Setting(settingSecNotice, "") == "" {
		st.SetSetting(settingSecNotice, "1")
	}
	s.routes()
	s.registerItemRoutes()
	s.installRegistryAuth()
	return s, nil
}

// SetupCode returns the one-time code needed on /setup while no user exists.
// It is printed to the log at start-up so only someone with log access can claim a fresh install.
func (s *Server) SetupCode() string {
	s.setupMu.Lock()
	defer s.setupMu.Unlock()
	if s.Store.CountUsers() > 0 {
		return ""
	}
	if s.setupCode == "" {
		if c := os.Getenv("UPDMON_SETUP_CODE"); c != "" {
			s.setupCode = c
		} else {
			codes, _ := auth.NewBackupCodes(1)
			s.setupCode = codes[0]
		}
	}
	return s.setupCode
}

// Mount adds an extra route (used for the Home Assistant callback). Call before serving.
func (s *Server) Mount(pattern string, h http.Handler) { s.mux.Handle(pattern, h) }

func (s *Server) Handler() http.Handler {
	return s.secureHeaders(s.mux)
}

func (s *Server) secureHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self'; img-src 'self' data:; font-src 'self'; connect-src 'self'; form-action 'self'; frame-ancestors 'none'; base-uri 'none'")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Cross-Origin-Opener-Policy", "same-origin")
		h.Set("Cross-Origin-Resource-Policy", "same-origin")
		h.Set("Permissions-Policy", "camera=(), microphone=(), geolocation=(), payment=(), usb=()")
		if s.Secure {
			h.Set("Strict-Transport-Security", "max-age=31536000")
		}
		if !strings.HasPrefix(r.URL.Path, "/static/") {
			h.Set("Cache-Control", "no-store")
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) routes() {
	static, _ := fs.Sub(assets, "static")
	s.mux.Handle("GET /static/", http.StripPrefix("/static/", http.FileServerFS(static)))
	s.mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, "ok") })

	s.mux.HandleFunc("GET /setup", s.setupForm)
	s.mux.HandleFunc("POST /setup", s.setupPost)
	s.mux.HandleFunc("GET /login", s.loginForm)
	s.mux.HandleFunc("POST /login", s.loginPost)
	s.mux.HandleFunc("GET /login/second", s.secondForm)
	s.mux.HandleFunc("POST /login/second", s.secondPost)
	s.mux.HandleFunc("GET /login/push", s.pushStatus)
	s.mux.HandleFunc("POST /login/push", s.pushStart)
	s.mux.HandleFunc("GET /login/oidc", s.oidcStart)
	s.mux.HandleFunc("GET /login/oidc/callback", s.oidcCallback)
	s.mux.HandleFunc("GET /reauth", s.protected(s.reauthPage))
	s.mux.HandleFunc("POST /reauth", s.protected(s.reauthStart))
	s.mux.HandleFunc("GET /totp/setup", s.enrolForm)
	s.mux.HandleFunc("POST /totp/setup", s.enrolPost)
	s.mux.HandleFunc("GET /alive", s.protected(s.alive))
	s.mux.HandleFunc("POST /alive", s.protected(s.alive))
	s.mux.HandleFunc("POST /logout", s.protected(s.logout))
	s.mux.HandleFunc("POST /theme", s.protected(s.themeToggle))
	s.mux.HandleFunc("POST /nav", s.protected(s.navToggle))

	s.mux.HandleFunc("GET /{$}", s.protected(s.dashboard))
	s.mux.HandleFunc("POST /scan", s.protected(s.scanAll))
	s.mux.HandleFunc("POST /scan/{id}", s.protected(s.scanOne))
	s.mux.HandleFunc("GET /apps", s.protected(s.appsForm))
	s.mux.HandleFunc("POST /apps", s.protectedMax(4<<20, s.appsPost))
	s.mux.HandleFunc("POST /apps/order", s.protected(s.appsOrder))
	s.mux.HandleFunc("GET /widgets", s.protected(func(w http.ResponseWriter, r *http.Request, ses *Sess) { redirect(w, r, "/?edit=1") })) // the page is part of Customise now
	s.registerBoardRoutes()
	s.mux.HandleFunc("GET /systems", s.protected(s.systemsPage))
	s.mux.HandleFunc("GET /systems/new", s.protected(s.systemForm))
	s.mux.HandleFunc("POST /systems/new", s.protected(s.systemSave))
	s.mux.HandleFunc("GET /systems/{id}", s.protected(s.systemForm))
	s.mux.HandleFunc("POST /systems/{id}", s.protected(s.systemSave))
	s.mux.HandleFunc("POST /systems/{id}/delete", s.protected(s.systemDelete))
	s.mux.HandleFunc("GET /systems/{id}/credentials", s.protected(s.credPopup))
	s.mux.HandleFunc("POST /systems/{id}/credentials", s.protected(s.credPopupPost))
	s.mux.HandleFunc("POST /credentials/{id}/test", s.protected(s.credentialTest))
	s.mux.HandleFunc("GET /credentials/{id}/rotate", s.protected(s.rotateForm))
	s.mux.HandleFunc("POST /credentials/{id}/rotate", s.protected(s.rotatePost))
	s.mux.HandleFunc("GET /settings/alerts", s.protected(s.alerts))
	s.mux.HandleFunc("GET /systems/credentials", s.protected(s.credentials))
	s.moved("/settings/credentials", "/systems/credentials")
	s.mux.HandleFunc("GET /systems/{id}/credentials/forget", s.protected(s.credForget))
	s.mux.HandleFunc("GET /systems/{id}/details", s.protected(s.systemDetails))
	s.mux.HandleFunc("GET /systems/{id}/delete", s.protected(s.systemDelete))
	s.mux.HandleFunc("POST /systems/{id}/runs-on", s.protected(s.runsOnPost))
	s.mux.HandleFunc("GET /settings/audit", s.protected(s.auditPage))
	s.mux.HandleFunc("POST /settings/audit", s.protected(s.auditKeepPost))
	s.mux.HandleFunc("POST /settings/restore", s.protectedMax(maxBackup+1<<20, s.restorePost))
	s.moved("/settings/appearance/look", "/settings/appearance")
	s.mux.HandleFunc("GET /settings/backup", s.protected(s.settings))
	s.mux.HandleFunc("GET /settings/security", s.protected(s.settings))
	// Old addresses keep working: each page now lives inside another one.
	s.moved("/bookmarks", "/apps")
	s.moved("/arrange", "/systems")
	s.moved("/board", "/settings/appearance")
	s.moved("/alerts", "/settings/alerts")
	s.moved("/credentials", "/systems/credentials")
	s.moved("/audit", "/settings/audit")
	s.moved("/history", "/#history")
	s.moved("/status", "/#history")
	s.moved("/patch", "/automation?view=updates")
	s.moved("/schedules", "/automation")
	s.moved("/scripts", "/automation?view=scripts")
	s.moved("/containers", "/systems?type=container")
	s.moved("/guests", "/systems?type=vm")
	s.mux.HandleFunc("POST /alerts", s.protected(s.alertsPost))
	s.mux.HandleFunc("GET /settings", s.protected(s.settings))
	s.mux.HandleFunc("POST /settings", s.protected(s.settingsPost))
	s.mux.HandleFunc("GET /settings/pushtest", s.protected(s.pushTest))
	s.registerPatchRoutes()
	s.registerDockerRoutes()
	s.registerGuestRoutes()
	s.registerRowPowerRoutes()
	s.registerHostPowerRoutes()
	s.registerNewRoutes()
	s.registerLogoRoutes()
	s.registerTaskRoutes()
	s.registerScriptRoutes()
	s.registerJobRoutes()
	s.registerSummaryRoutes()
	s.mux.HandleFunc("GET /start", s.protected(s.guidePage))
	s.mux.HandleFunc("POST /start/test/{id}", s.protected(s.guideTest))
	s.mux.HandleFunc("POST /start/dismiss", s.protected(s.guideDismiss))
}

// moved redirects a GET on an old address to its new home, keeping the one-off message.
func (s *Server) moved(from, to string) {
	s.mux.HandleFunc("GET "+from, s.protected(func(w http.ResponseWriter, r *http.Request, ses *Sess) {
		dest := to
		if m := r.URL.Query().Get("m"); m != "" {
			frag := ""
			if i := strings.Index(to, "#"); i >= 0 {
				dest, frag = to[:i], to[i:]
			}
			sep := flashParam(m)
			if strings.Contains(dest, "?") {
				sep = "&" + sep[1:]
			}
			dest += sep + frag
		}
		http.Redirect(w, r, dest, http.StatusSeeOther)
	}))
}

// ---- session handling

type Sess struct {
	User    *store.User
	S       *store.Session
	counted bool // this request is counted as an action
}

func (s *Server) cookieName() string {
	if s.Secure {
		return "__Host-updmon_session"
	}
	return "updmon_session"
}

func (s *Server) setCookie(w http.ResponseWriter, token string, ttl time.Duration) {
	http.SetCookie(w, &http.Cookie{Name: s.cookieName(), Value: token, Path: "/", HttpOnly: true, Secure: s.Secure,
		SameSite: http.SameSiteStrictMode, MaxAge: int(ttl.Seconds())})
}

func (s *Server) clearCookie(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{Name: s.cookieName(), Value: "", Path: "/", HttpOnly: true, Secure: s.Secure, MaxAge: -1})
}

func (s *Server) session(r *http.Request) *Sess {
	c, err := r.Cookie(s.cookieName())
	if err != nil || c.Value == "" {
		return nil
	}
	ss, err := s.Store.Session(auth.TokenID(c.Value))
	if err != nil {
		return nil
	}
	if ss.Stage == "full" && s.sessionLeft(ss) <= 0 {
		s.Store.DeleteSession(ss.ID)
		return nil
	}
	u, err := s.Store.UserByID(ss.UserID)
	if err != nil {
		return nil
	}
	return &Sess{User: u, S: ss}
}

// newSession creates a session in the given stage and sets its cookie.
func (s *Server) newSession(w http.ResponseWriter, r *http.Request, userID int64, stage string, ttl time.Duration) (*store.Session, error) {
	token, id := auth.NewToken()
	csrfTok, _ := auth.NewToken()
	ss := store.Session{ID: id, UserID: userID, Stage: stage, CSRF: csrfTok, Expires: time.Now().Add(ttl), IP: s.clientIP(r), UA: userAgent(r)}
	if err := s.Store.CreateSession(ss); err != nil {
		return nil, err
	}
	s.setCookie(w, token, ttl)
	return &ss, nil
}

// promote swaps a half-way session for a full one under a new token (no session fixation).
func (s *Server) promote(w http.ResponseWriter, old *Sess) error {
	token, id := auth.NewToken()
	ttl := s.sessionTTL()
	if err := s.Store.PromoteSession(old.S.ID, id, time.Now().Add(ttl)); err != nil {
		return err
	}
	s.setCookie(w, token, ttl)
	return nil
}

func (s *Server) protected(h func(http.ResponseWriter, *http.Request, *Sess)) http.HandlerFunc {
	return s.protectedMax(1<<20, h)
}

// protectedMax is protected with its own limit on the size of a posted body (uploads need more).
func (s *Server) protectedMax(limit int64, h func(http.ResponseWriter, *http.Request, *Sess)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if s.Store.CountUsers() == 0 {
			http.Redirect(w, r, "/setup", http.StatusSeeOther)
			return
		}
		ses := s.session(r)
		if ses == nil || ses.S.Stage != "full" {
			http.Redirect(w, r, "/login", http.StatusSeeOther)
			return
		}
		if r.Method == http.MethodPost {
			r.Body = http.MaxBytesReader(w, r.Body, limit)
			if strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/form-data") {
				if err := r.ParseMultipartForm(min(limit, 8<<20)); err != nil { // the rest waits on disk
					s.fail(w, r, ses, http.StatusRequestEntityTooLarge, "That upload is too large.")
					return
				}
			}
			if err := r.ParseForm(); err != nil || !auth.EqualConst(r.FormValue("csrf"), ses.S.CSRF) {
				s.fail(w, r, ses, http.StatusForbidden, "The page expired or the request did not come from this site. Reload the page and try again.")
				return
			}
			// every action is limited here, so none can be forgotten; staying signed in and signing out always work
			if r.URL.Path != "/alive" && r.URL.Path != "/logout" {
				if code, msg := s.act(r, ses); code != 0 {
					s.fail(w, r, ses, code, msg)
					return
				}
			}
		}
		s.touchSession(r, ses)
		s.Runner.Touch() // a person is here: the live poll keeps running for the next ten minutes
		h(w, r, ses)
	}
}

func (s *Server) clientIP(r *http.Request) string {
	if s.TrustProxy {
		// The last entry is the one our own proxy appended. Earlier ones were sent by the client
		// and can say anything, so using them would let a client pick its own address.
		if xf := r.Header.Get("X-Forwarded-For"); xf != "" {
			parts := strings.Split(xf, ",")
			if ip := strings.TrimSpace(parts[len(parts)-1]); ip != "" {
				return ip
			}
		}
	}
	h, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return h
}

// ---- rendering

type navItem struct{ Path, Label string }

// nav is the three sections at the top of the sidebar; Settings sits at the bottom (navSettings). On a phone all four
// are the bottom tab bar. Everything else is reached from inside a section.
var nav = []navItem{{"/", "Overview"}, {"/systems", "Systems"}, {"/automation", "Automation"}}

var navSettings = navItem{"/settings", "Settings"}

// navHome maps pages that live inside another section to the section's own path, so its tab stays lit.
var navHome = map[string]string{
	"/apps": "/", "/start": "/", "/board": "/",
	"/guests": "/systems", "/containers": "/systems", "/schedules": "/automation", "/scripts": "/automation", "/jobs": "/automation",
	"/credentials": "/systems", "/alerts": "/settings", "/audit": "/settings",
	"/patch": "/automation",
}

// navAt is the sidebar section a path belongs to.
func navAt(path string) string {
	for p, home := range navHome {
		if path == p || strings.HasPrefix(path, p+"/") {
			return home
		}
	}
	return path
}

func (s *Server) render(w http.ResponseWriter, r *http.Request, ses *Sess, page string, status int, data map[string]any) {
	t := s.pages[page]
	if t == nil {
		http.Error(w, "no such page", 500)
		return
	}
	if data == nil {
		data = map[string]any{}
	}
	data["Version"] = s.Version
	if ses != nil && ses.S.Stage == "full" {
		if ts, err := s.Store.Targets(); err == nil {
			data["JumpSystems"] = ts
		}
	}
	s.setRefresh(page, data)
	data["Path"] = r.URL.Path
	// Pages that belong to a section keep that section lit in the sidebar.
	data["NavAt"] = navAt(r.URL.Path)
	q := r.URL.Query()
	q.Del("auto")
	q.Del("m") // the one-off message is not part of the page to come back to
	data["Here"] = r.URL.Path
	if len(q) > 0 {
		data["Here"] = r.URL.Path + "?" + q.Encode()
	}
	q.Set("auto", "1") // the refresh without JavaScript is not someone using the page
	data["AutoURL"] = r.URL.Path + "?" + q.Encode()
	ap := s.appearance()
	data["Ap"] = ap
	data["Board"] = s.board()
	if ses != nil && ses.S.Stage == "full" {
		data["Nav"] = nav
		data["NavSettings"] = navSettings
		data["User"] = ses.User.Name
		data["Initial"] = initial(ses.User.Name)
		data["ThemeNext"] = themeName[nextTheme(ap.Pick)]
		data["ThemeNow"] = themeName[ap.Pick]
		data["Badges"] = s.navBadges()
		data["SecNotice"] = s.Store.Setting(settingSecNotice, "0") == "1"
	}
	if ses != nil {
		data["CSRF"] = ses.S.CSRF
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	if err := t.ExecuteTemplate(w, "layout", data); err != nil {
		log.Printf("render %s: %v", page, err)
	}
}

func (s *Server) fail(w http.ResponseWriter, r *http.Request, ses *Sess, status int, msg string) {
	s.render(w, r, ses, "error", status, map[string]any{"Title": "Something went wrong", "Message": msg})
}

func (s *Server) actor(ses *Sess) string { return ses.User.Name }

func redirect(w http.ResponseWriter, r *http.Request, to string) {
	http.Redirect(w, r, to, http.StatusSeeOther)
}

func flashParam(code string) string { return "?m=" + url.QueryEscape(code) }
func flashCode(code string) string  { return url.QueryEscape(code) }

var flashes = map[string]string{
	"scan-started":     "Check started. This page refreshes while it runs.",
	"scan-busy":        "A check is already running.",
	"saved":            "Saved.",
	"imported":         "Layout imported.",
	"deleted":          "Removed.",
	"signedout":        "Signed out.",
	"settings":         "Saved.",
	"pushok":           "Phone approval works. You can now choose it as the second check.",
	"rotated":          "Rotated. The new credential was tested before the old one was replaced.",
	"armed":            "Armed. The machine will run the update by itself at the time shown. You can close this page.",
	"ctr-start":        "Started.",
	"ctr-stop":         "Stopped.",
	"ctr-restart":      "Restarted.",
	"guest-start":      "Start sent. Proxmox runs it in the background.",
	"guest-shutdown":   "Shutdown sent. The guest is asked to power off cleanly.",
	"logo-added":       "Logo added. Choose it on an app below.",
	"logo-removed":     "Logo removed.",
	"guest-reboot":     "Reboot sent. The guest is asked to restart cleanly.",
	"host-reboot":      "Reboot sent. The machine is restarting.",
	"host-shutdown":    "Shut down sent. The machine is powering off.",
	"guest-stop":       "Stop sent. The guest was powered off immediately.",
	"task-created":     "Scheduled. It runs by itself at the time shown.",
	"task-armed":       "Armed. The credential is held in memory only.",
	"task-storage-on":  "Tokens you arm from now on are kept encrypted, so those tasks survive a restart. Re-arm each task once to store its token.",
	"task-storage-off": "Back to memory only. Every stored token was erased.",
	"script-saved":     "Script saved.",
	"script-in-use":    "Script saved. Its schedules run the new commands from their next run.",
	"script-deleted":   "Script removed.",
	"script-started":   "Started. This page refreshes while it runs.",
	"task-paused":      "Paused.",
	"task-resumed":     "Resumed.",
	"task-deleted":     "Removed.",
	"task-ran":         "Ran it once. See the result on the task.",
	"cancelled":        "Cancelled. The timer was removed from the machine.",
	"job-cancelled":    "Job cancelled. Nothing was changed on the system.",
	"job-rolled-back":  "Rolled back. The previous image is running again.",
	"mode-saved":       "Mode saved. The change is in the audit log.",
	"policy-saved":     "Container policy saved. The change is in the audit log.",
	"access-saved":     "Saved. Lighthouse will only connect to that address and that host key.",
	"login-stored":     "Stored encrypted with the master key. It is used for updates on this system in Armed and Scheduled mode.",
	"window-saved":     "Saved. The automatic updates are set.",
	"login-removed":    "The stored login was erased.",
}

func flashFrom(r *http.Request) string { return flashes[r.URL.Query().Get("m")] }

// initial is the letter shown on the account button.
func initial(name string) string {
	name = strings.TrimPrefix(name, "oidc:")
	for _, r := range name {
		return strings.ToUpper(string(r))
	}
	return "?"
}

// sessionTTL is how long a sign-in lasts, from Settings > General (1 to 168 hours, default 12).
func (s *Server) sessionTTL() time.Duration {
	h, err := strconv.Atoi(s.Store.Setting("session_hours", "12"))
	if err != nil || h < 1 || h > 168 {
		h = 12
	}
	return time.Duration(h) * time.Hour
}

// refreshPages are the pages that show a running check or job, or what one is about to change. They
// reload while anything is running or a re-check is still to come.
var refreshPages = map[string]bool{"dashboard": true, "automation": true, "jobs": true, "systems": true, "system_updates": true}

// setRefresh decides the one meta refresh a page gets: the shortest of the running (3 s), widget and
// clock (60 s) intervals. The page asks for none of them directly any more: it sets Refresh,
// RefreshSlow or RefreshN, and the layout prints Meta.
func (s *Server) setRefresh(page string, data map[string]any) {
	if edit, _ := data["Edit"].(bool); !edit && refreshPages[page] && s.busy() {
		data["Refresh"] = true
	}
	best := 0
	use := func(n int) {
		if n > 0 && (best == 0 || n < best) {
			best = n
		}
	}
	if v, _ := data["Refresh"].(bool); v {
		use(3)
	}
	if v, _ := data["RefreshSlow"].(bool); v {
		use(60)
	}
	if n, _ := data["RefreshN"].(int); n > 0 {
		use(n)
	}
	if edit, _ := data["Edit"].(bool); !edit && livePages[page] {
		if n := s.liveRefreshSecs(); n > 0 {
			use(n)
		} // a page with live figures picks up each poll without a reload by hand
	}
	// The page is not reloaded. A page that shows running or live things (Live) opens an event stream and
	// fetches itself again in place when something changed, and once a minute so that "1 h ago" stays right.
	// Meta is only the fallback for a browser without JavaScript, printed inside <noscript>.
	edit, _ := data["Edit"].(bool)
	_, streaming := data["Stream"] // an open job streams its own log; swapping it would clobber the lines
	if !edit && !streaming && (best > 0 || refreshPages[page] || livePages[page]) {
		data["Live"] = true
		data["LiveEvery"] = best
		if best == 0 || best > 60 {
			data["LiveEvery"] = 60
		}
	}
	if best > 0 {
		data["Meta"] = best
	}
}
