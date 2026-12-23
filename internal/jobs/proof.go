package jobs

import (
	"errors"
	"time"
)

// ErrNoProof is why the engine will not run a scheduled power job by itself.
var ErrNoProof = errors.New("this power job has no record of who set it up. Create it again from Automation")

// NeedsPowerProof is true for the actions that cut or restart something: a container stop or restart,
// and a VM or LXC shutdown, reboot or stop. Starting needs no proof.
func (j *Job) NeedsPowerProof() bool {
	switch j.Kind {
	case KindDocker:
		return j.Action == "stop" || j.Action == "restart"
	case KindGuest:
		return j.Action != "start"
	}
	return false
}

// Prove records who armed the job. coded is false when the switch for a password and code was off at the time.
func (j *Job) Prove(by string, at time.Time, coded bool) {
	j.Set("armed_by", by)
	j.Set("armed_at", at.UTC().Format(time.RFC3339))
	j.Set("mfa_verified", map[bool]string{true: "1", false: "off"}[coded])
}

// HasProof reports whether the job carries the proof Prove writes.
func (j *Job) HasProof() bool {
	return (j.P("mfa_verified") == "1" || j.P("mfa_verified") == "off") && j.P("armed_by") != "" && j.P("armed_at") != ""
}
