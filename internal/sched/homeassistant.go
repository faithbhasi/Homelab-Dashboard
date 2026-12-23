package sched

import (
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/faithbhasi/homelab-dashboard/internal/checks"
	"github.com/faithbhasi/homelab-dashboard/internal/jobs"
	"github.com/faithbhasi/homelab-dashboard/internal/patch"
	"github.com/faithbhasi/homelab-dashboard/internal/runner"
	"github.com/faithbhasi/homelab-dashboard/internal/secrets"
	"github.com/faithbhasi/homelab-dashboard/internal/store"
)

// Home Assistant is updated through its own API (the update.install action), never over SSH. Its update login is
// a second long-lived token, kept in the place where other systems keep their SSH login, so everything that
// erases, locks or asks for that login holds for it too.

// HATokenUser stands where the SSH user name would be.
const HATokenUser = "update-token"

var (
	haPoll = 5 * time.Second
	haIdle = 5 * time.Minute  // how long an update may stay offered without Home Assistant working on it
	haWait = 45 * time.Minute // how long one update may take
)

// Endpoint says whether Lighthouse knows where to install updates of a system: a pinned SSH address, or the address of Home Assistant.
func Endpoint(tg *store.Target) error {
	if tg.Kind == "homeassistant" {
		if tg.Config["url"] == "" {
			return fmt.Errorf("%s has no address yet", tg.Name)
		}
		return nil
	}
	_, _, err := SSHEndpoint(tg)
	return err
}

// Connect signs in with an update login: over SSH to the pinned machine, or to the API of Home Assistant.
func (s *Scheduler) Connect(ctx context.Context, tg *store.Target, c patch.Cred) (patch.Executor, error) {
	if tg.Kind == "homeassistant" {
		return noShell{}, s.haPing(ctx, tg, c)
	}
	addr, hk, err := SSHEndpoint(tg)
	if err != nil {
		return nil, err
	}
	return s.Dial(ctx, addr, hk, c)
}

type noShell struct{}

func (noShell) Root(context.Context, string) (string, error) {
	return "", errors.New("Home Assistant is updated through its API, not with commands")
}
func (noShell) Close() error { return nil }

func haClient(tg *store.Target, timeout time.Duration) *http.Client {
	c := checks.HTTPClient(runner.TLSFor(tg.Config), timeout)
	c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse } // the token goes to the saved address only
	return c
}

func haURL(tg *store.Target) string { return strings.TrimRight(tg.Config["url"], "/") }

// NotCheckToken refuses the token of the checks as an update token: what may only look never installs.
func (s *Scheduler) NotCheckToken(tg *store.Target, token string) error {
	if tg.Kind != "homeassistant" || tg.SecretSealed == "" {
		return nil
	}
	plain, err := s.Box.Open(tg.SecretSealed, tg.AAD())
	defer secrets.Zero(plain)
	if err == nil && subtle.ConstantTimeCompare(bytes.TrimSpace(plain), []byte(strings.TrimSpace(token))) == 1 {
		return errors.New("this is the token used for checks, which never installs anything. Create a second long-lived token for updates")
	}
	return nil
}

// haPing checks an update token without changing anything.
func (s *Scheduler) haPing(ctx context.Context, tg *store.Target, c patch.Cred) error {
	if c.User != HATokenUser || len(c.Password) == 0 { // a login saved for SSH must not travel to its API
		return errors.New("Home Assistant needs an update token, not an SSH login. Save one under Credentials")
	}
	token := string(c.Password)
	if err := s.NotCheckToken(tg, token); err != nil {
		return err
	}
	if _, err := haCall(ctx, haClient(tg, 20*time.Second), "GET", haURL(tg)+"/api/", token, nil); err != nil {
		return haPlain(err)
	}
	return nil
}

func haPlain(err error) error {
	var st checks.HAStatus
	if errors.As(err, &st) && (st == 401 || st == 403) {
		return fmt.Errorf("Home Assistant did not accept the update token (HTTP %d). Create a new one and save it", int(st))
	}
	return err
}

func haCall(ctx context.Context, c *http.Client, method, url, token string, body any) (string, error) {
	var b []byte
	if body != nil {
		b, _ = json.Marshal(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, url, bytes.NewReader(b))
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	out, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<10))
	if resp.StatusCode/100 != 2 {
		return strings.TrimSpace(string(out)), checks.HAStatus(resp.StatusCode)
	}
	return "", nil
}

// haParams are the job parameters for what a check found. No items means everything that waits when the job runs.
func haParams(items []string) map[string]string {
	cmds := "# asks Home Assistant to install each of these (its update.install action), with a backup first where it can make one:"
	for _, i := range items {
		cmds += "\n" + i
	}
	if len(items) == 0 {
		cmds += "\neverything that waits in Home Assistant at that moment"
	}
	return map[string]string{"items": strings.Join(items, "\n"), "commands": cmds}
}

// systemUpdate is a KindOS job: Home Assistant has its own way, every other machine the hand-off timer.
type systemUpdate struct {
	osUpdate
}

func (x systemUpdate) ha(j *jobs.Job) *store.Target {
	if tg, err := x.s.Store.Target(j.TargetID); err == nil && tg.Kind == "homeassistant" {
		return tg
	}
	return nil
}

func (x systemUpdate) Precheck(ctx context.Context, j *jobs.Job, l *jobs.Log) error {
	tg := x.ha(j)
	if tg == nil {
		return x.osUpdate.Precheck(ctx, j, l)
	}
	if !tg.Mode().AtLeast(jobs.TrustManual) {
		return fmt.Errorf("updates are off for %s (Notify only). Change its mode first", tg.Name)
	}
	c, err := x.s.Login(j, tg)
	if err != nil {
		return err
	}
	defer secrets.Zero(c.Password)
	if err := x.s.haPing(ctx, tg, c); err != nil {
		return err
	}
	l.Printf("Home Assistant accepts the update token.")
	return nil
}

func (x systemUpdate) Verify(ctx context.Context, j *jobs.Job, l *jobs.Log) error {
	if x.ha(j) == nil {
		return x.osUpdate.Verify(ctx, j, l)
	}
	l.Printf("Home Assistant answers and no longer offers these updates.")
	return nil
}

func (x systemUpdate) Execute(ctx context.Context, j *jobs.Job, l *jobs.Log) error {
	tg := x.ha(j)
	if tg == nil {
		return x.osUpdate.Execute(ctx, j, l)
	}
	cred, err := x.s.Login(j, tg)
	if err != nil {
		return err
	}
	defer secrets.Zero(cred.Password)
	token := string(cred.Password)
	all, err := checks.HAUpdates(ctx, haClient(tg, time.Minute), haURL(tg), token)
	if err != nil {
		return haPlain(err)
	}
	var todo []checks.HAUpdate
	for _, u := range all {
		switch {
		case !u.Waiting():
		case j.P("items") != "" && !slices.Contains(strings.Split(j.P("items"), "\n"), u.Text()):
			l.Printf("Left out: %s was not in the list this update was started with.", u.Text())
		case u.Features&1 == 0:
			l.Printf("Left out: %s can only be updated from its own page.", u.Text())
		default:
			todo = append(todo, u)
		}
	}
	if len(todo) == 0 && j.P("items") == "" {
		l.Printf("Home Assistant has nothing to install.")
		return nil
	}
	if len(todo) == 0 {
		return errors.New("none of the updates can be installed: they changed since the last check, or they can only be installed from their own page")
	}
	slices.SortStableFunc(todo, func(a, b checks.HAUpdate) int {
		if d := haRank(a.Entity) - haRank(b.Entity); d != 0 {
			return d
		}
		return strings.Compare(a.Entity, b.Entity)
	})
	for _, u := range todo {
		l.Printf("Installing %s.", u.Text())
		if err := haInstall(ctx, tg, token, u, l); err != nil {
			return fmt.Errorf("%s: %w", u.Name, haPlain(err))
		}
		l.Printf("%s is installed.", u.Name)
	}
	return nil
}

// haRank puts what restarts Home Assistant last: add-ons and devices, then the Supervisor, Core and the operating system.
func haRank(entity string) int {
	return 1 + slices.Index([]string{"update.home_assistant_supervisor_update", "update.home_assistant_core_update", "update.home_assistant_operating_system_update"}, entity)
}

// haInstall asks for one update and waits until Home Assistant no longer offers it. Installing Core or the
// operating system restarts it, so a lost connection is expected.
func haInstall(ctx context.Context, tg *store.Target, token string, u checks.HAUpdate, l *jobs.Log) error {
	body := map[string]any{"entity_id": u.Entity}
	if u.Features&8 != 0 {
		body["backup"] = true
	}
	var st checks.HAStatus
	if out, err := haCall(ctx, haClient(tg, 2*time.Minute), "POST", haURL(tg)+"/api/services/update/install", token, body); errors.As(err, &st) && st != 502 && st != 504 {
		l.Output(out)
		return err
	} else if err != nil {
		l.Printf("Home Assistant is still working on it, or restarting.")
	}
	c := haClient(tg, 30*time.Second)
	idle, end := time.Now(), time.Now().Add(haWait)
	for time.Now().Before(end) {
		now, err := checks.HAUpdates(ctx, c, haURL(tg), token)
		if errors.As(err, &st) && (st == 401 || st == 403) {
			return err
		}
		i := slices.IndexFunc(now, func(x checks.HAUpdate) bool { return x.Entity == u.Entity })
		switch {
		case err != nil || i < 0 || now[i].State != "on" && now[i].State != "off" || now[i].Busy:
			idle = time.Now() // restarting, starting up or working
		case now[i].State == "off" || now[i].Installed == u.Latest:
			return nil
		case time.Since(idle) > haIdle:
			return errors.New("Home Assistant still offers it and is not working on it. Look at its own log")
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(haPoll):
		}
	}
	return fmt.Errorf("it did not finish within %s", haWait)
}
