package store

import (
	"encoding/json"
	"strconv"

	"github.com/faithbhasi/lighthouse/internal/checks"
	"github.com/faithbhasi/lighthouse/internal/jobs"
)

// Mode is how far Lighthouse may go on this system. A system is Manual unless a person locked it to
// Notify only: updates need a login typed for each one. Armed and Scheduled are set by Lighthouse
// itself when a person chooses to remember a login or to schedule updates (each needs the password
// and a fresh code); they are not a choice the person has to make first.
func (t *Target) Mode() jobs.Trust {
	if m := jobs.Trust(t.Config["mode"]); m.Valid() {
		return m
	}
	return jobs.TrustManual
}

// NotifyOnly is the per-system lock: the system is watched and alerted about, and never updated.
func (t *Target) NotifyOnly() bool { return t.Mode() == jobs.TrustNotify }

// SetMode saves a mode. It also keeps the older patching switch in step, so everything that checks it
// agrees: any mode above Notify turns patching on.
func (s *Store) SetMode(id int64, m jobs.Trust) error {
	t, err := s.Target(id)
	if err != nil {
		return err
	}
	cfg := map[string]string{}
	for k, v := range t.Config {
		cfg[k] = v
	}
	cfg["mode"] = string(m)
	if err := s.UpdateTarget(id, t.Name, cfg); err != nil {
		return err
	}
	return s.SetPatchEnabled(id, m != jobs.TrustNotify)
}

const settingPolicies = "container_policy"

func policyKey(tid int64, name string) string { return strconv.FormatInt(tid, 10) + ":" + name }

func (s *Store) policies() map[string]string {
	m := map[string]string{}
	json.Unmarshal([]byte(s.Setting(settingPolicies, "{}")), &m)
	return m
}

// ContainerPolicy is the policy a person chose for a container, or the default for its kind:
// databases, DNS servers and Lighthouse itself are Never, everything else is Manual.
func (s *Store) ContainerPolicy(tid int64, name, image string) jobs.Policy {
	if p := jobs.Policy(s.policies()[policyKey(tid, name)]); p.Valid() {
		return p
	}
	p := jobs.DefaultPolicy(jobs.Classify(image, name))
	if checks.IsSelf(checks.Container{Name: name}) {
		return jobs.PolicyNever
	}
	if checks.IsProxy(checks.Container{Name: name, Image: image}) {
		return p // Lighthouse reads Docker through it, so it updates by itself only when a person ticks it by name
	}
	if t, err := s.Target(tid); p == jobs.PolicyManual && err == nil && t.Config["win_on"] == "1" && t.Config["win_all"] == "1" {
		return jobs.PolicyAuto // "every container here may update by itself" (sched.Window.All)
	}
	return p
}

// ExplicitPolicy reports whether a person chose the policy (rather than the default applying).
func (s *Store) ExplicitPolicy(tid int64, name string) bool {
	return jobs.Policy(s.policies()[policyKey(tid, name)]).Valid()
}

// SetContainerPolicy saves a policy. An empty policy goes back to the default.
func (s *Store) SetContainerPolicy(tid int64, name string, p jobs.Policy) error {
	m := s.policies()
	if p == "" {
		delete(m, policyKey(tid, name))
	} else if p.Valid() {
		m[policyKey(tid, name)] = string(p)
	}
	b, _ := json.Marshal(m)
	return s.SetSetting(settingPolicies, string(b))
}
