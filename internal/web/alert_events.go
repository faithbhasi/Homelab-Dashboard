package web

import (
	"context"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/faithbhasi/homelab-dashboard/internal/jobs"
	"github.com/faithbhasi/homelab-dashboard/internal/notify"
	"github.com/faithbhasi/homelab-dashboard/internal/runner"
	"github.com/faithbhasi/homelab-dashboard/internal/store"
)

// alertFor is the box under Settings, Alerts that an entry of the audit log falls under, or nothing. Available
// updates and failing checks are told by the runner, because those are told once and not at every check.
func alertFor(a store.AuditRow) string {
	auto := a.Actor == "schedule" || strings.HasPrefix(a.Actor, "schedule:")
	job := func(byItself, byPerson string) string {
		if auto {
			return byItself
		}
		return byPerson
	}
	switch a.Action {
	case "login":
		return "signin"
	case "logout", "device-signout":
		return "signout"
	case "login-failed", "lockout", "second-check-failed", "sso-failed", "push-denied", "push-failed", "reauth-failed":
		return "signfail"
	case "password-changed", "totp-changed", "totp-enrolled", "backup-codes-regenerated", "second-check-changed", "security-switches", "session-limits", "audit-keep",
		"alerts-changed", "alert-channel-added", "alert-channel-removed", "backup-downloaded", "summary-token-made":
		return "security"
	case "scan":
		if a.Check != nil && a.Check.State == "" && !strings.HasPrefix(a.Actor, "after ") {
			return "check"
		}
	case "job-run":
		return job("autorun", "run")
	case "job-done":
		return job("autook", "runok")
	case "job-failed", "job-rolled-back", "job-rollback-failed", "task-skipped", "window-sync-failed":
		return job("autofail", "runfail")
	case "update-at", "update-window", "task-create", "window-saved":
		return "scheduled"
	case "state-stopped", "host-shutdown":
		return "stopped"
	case "state-started", "container-restart", "guest-reboot", "host-reboot": // a plain start or stop is seen by the next reading
		return "started"
	case "state-crashed":
		return "crashed"
	case "state-down", "state-up":
		return "down"
	}
	switch head, _, _ := strings.Cut(a.Action, "-"); {
	case strings.HasSuffix(a.Action, "-denied"): // a wrong password or code for an action
		return "signfail"
	case strings.HasSuffix(a.Action, "-failed") && (head == "container" || head == "guest" || head == "host"):
		return "crashed"
	}
	return ""
}

// queueAlert is called for each entry of the audit log. It never waits: when the queue is full the entry is only counted.
func (s *Server) queueAlert(a store.AuditRow) {
	key := alertFor(a)
	if key == "" || !runner.AlertOn(s.Store, key) {
		return
	}
	select {
	case s.alertq <- s.alertText(a):
	default:
		s.alertMissed.Add(1)
	}
}

func (s *Server) alertText(a store.AuditRow) string {
	what, _, _ := auditWords(a.Action)
	detail, more := a.Detail, ""
	if a.Check != nil {
		what, detail = checkWords(a.Check, a.Detail)
		for _, x := range a.Check.Systems {
			switch {
			case x.Err != "":
				more += "\n  " + x.Name + ": failed, " + x.Err
			case x.State != "":
				more += "\n  " + x.Name + ": " + x.State
			default:
				more += "\n  " + x.Name + ": " + plural(x.Found, "update waiting", "updates waiting")
			}
		}
	}
	at := a.TS.Format("2 Jan 2006, 15:04:05")
	if s.Store.Setting("clock", "24") == "12" {
		at = a.TS.Format("2 Jan 2006, 3:04:05 PM")
	}
	line := what
	if detail != "" {
		line += ": " + detail
	}
	if who := auditWho(a.Actor); who != "Lighthouse" {
		line += " · " + who
	}
	return jobs.Redact(line+" · "+at) + jobs.Redact(more)
}

// AlertLoop sends what is queued until ctx ends. What happens close together becomes one message, so somebody
// guessing passwords cannot flood a phone.
func (s *Server) AlertLoop(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case first := <-s.alertq:
			time.Sleep(2 * time.Second)
			s.sendAlerts(ctx, first)
			time.Sleep(5 * time.Second)
		}
	}
}

// sendAlerts sends one message with first and everything else that waits.
func (s *Server) sendAlerts(ctx context.Context, first string) {
	lines := []string{first}
	for len(s.alertq) > 0 {
		lines = append(lines, <-s.alertq)
	}
	n := len(lines) + int(s.alertMissed.Swap(0))
	head, _, _ := strings.Cut(first, ": ")
	title := "Lighthouse: " + head
	if n > 1 {
		title = fmt.Sprintf("Lighthouse: %d events", n)
	}
	body, shown := "", 0
	for _, l := range lines {
		if shown > 0 && len(body)+len(l) > 1400 {
			break
		}
		body += notify.Cut(l, 1400) + "\n"
		shown++
	}
	if n > shown {
		body += fmt.Sprintf("...and %d more, see the audit log", n-shown)
	}
	if err := s.Runner.Send(ctx, title, strings.TrimSpace(body)); err != nil {
		log.Printf("alert delivery failed: %v", err)
		s.Store.Audit("system", "alert-failed", err.Error())
	}
}
