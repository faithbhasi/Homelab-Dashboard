package sched

import (
	"context"
	"errors"
	"fmt"
	"net"
	"slices"
	"strconv"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/faithbhasi/lighthouse/internal/checks"
	"github.com/faithbhasi/lighthouse/internal/jobs"
	"github.com/faithbhasi/lighthouse/internal/patch"
	"github.com/faithbhasi/lighthouse/internal/secrets"
	"github.com/faithbhasi/lighthouse/internal/store"
	"github.com/faithbhasi/lighthouse/internal/updater"
)

// JobKey is where the SSH login typed for one job is held in memory.
func JobKey(id int64) string { return "job:" + strconv.FormatInt(id, 10) }

// SSHCredKey is where the encrypted login of a system in Armed or Scheduled mode is kept.
func SSHCredKey(targetID int64) string { return "ssh:" + strconv.FormatInt(targetID, 10) }

// SSHEndpoint is the pinned address and host key Lighthouse connects to for a system. Both are set
// on the system's update settings. Nothing else is ever dialled.
func SSHEndpoint(tg *store.Target) (addr string, hk ssh.PublicKey, err error) {
	a, key := strings.TrimSpace(tg.Config["patch_addr"]), tg.Config["patch_host_key"]
	if a == "" || key == "" {
		return "", nil, fmt.Errorf("%s has no saved SSH address and host key yet. Open its update settings, enter the machine's IP address and scan its host key", tg.Name)
	}
	hk, _, _, _, err = ssh.ParseAuthorizedKey([]byte(key))
	if err != nil {
		return "", nil, fmt.Errorf("the saved SSH host key for %s is not valid. Scan it again", tg.Name)
	}
	if _, _, e := net.SplitHostPort(a); e != nil {
		a = net.JoinHostPort(strings.Trim(a, "[]"), "22")
	}
	return a, hk, nil
}

// Login finds the SSH login for a job: the one typed for this job and held in memory, or, for a system
// in Armed or Scheduled mode, the stored encrypted one.
func (s *Scheduler) Login(j *jobs.Job, tg *store.Target) (patch.Cred, error) {
	var cred patch.Cred
	have := false
	s.Vault.With(JobKey(j.ID), func(b []byte) error {
		c, e := decodeCred(b)
		cred, have = c, e == nil
		return e
	})
	if have {
		return cred, nil
	}
	if tg.Mode().AtLeast(jobs.TrustArmed) {
		if sealed := s.Store.Cred(SSHCredKey(tg.ID)); sealed != "" {
			b, err := s.Box.Open(sealed, store.CredAAD(SSHCredKey(tg.ID)))
			if err != nil {
				return cred, errors.New("the stored SSH login could not be read. Store it again")
			}
			c, err := decodeCred(b)
			secrets.Zero(b)
			if err == nil {
				return c, nil
			}
		}
		return cred, fmt.Errorf("%s is in %s mode but has no stored SSH login. Store one in its update settings", tg.Name, tg.Mode().Label())
	}
	return cred, errors.New("the SSH login typed for this job is gone (it is held for two hours, or Lighthouse restarted). Preview the update again")
}

// dial opens an SSH session to the system of a job.
func (s *Scheduler) dial(ctx context.Context, j *jobs.Job, tg *store.Target) (patch.Executor, error) {
	addr, hk, err := SSHEndpoint(tg)
	if err != nil {
		return nil, err
	}
	cred, err := s.Login(j, tg)
	if err != nil {
		return nil, err
	}
	defer func() {
		secrets.Zero(cred.Password)
		secrets.Zero(cred.Key)
		secrets.Zero(cred.Passphrase)
	}()
	dctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	ex, err := s.Dial(dctx, addr, hk, cred)
	if err != nil {
		return nil, fmt.Errorf("could not sign in to %s: %s", addr, Plain(err))
	}
	return ex, nil
}

// ContainerPlan is everything about a container update that can be known before anything is run.
type ContainerPlan struct {
	Target    *store.Target
	Container checks.Container
	Compose   updater.Compose
	Policy    jobs.Policy
	Class     jobs.Class
	Commands  [][]string
	Self      bool   // Lighthouse itself: the last command replaces the program that runs it
	Manual    string // why Lighthouse cannot update it, when it cannot ("update manually")
}

// PlanContainer looks the container up through the read-only Docker API and reads its compose labels.
// Nothing is changed. A container that cannot be updated says why in Manual.
func (s *Scheduler) PlanContainer(ctx context.Context, tg *store.Target, name string) (*ContainerPlan, error) {
	if tg.Kind != "docker" {
		return nil, errors.New("not a Docker system")
	}
	items, err := checks.DockerContainers(ctx, s.DockerClient(), tg.Config["url"])
	if err != nil {
		return nil, err
	}
	for _, c := range items {
		if c.Name != name {
			continue
		}
		p := &ContainerPlan{Target: tg, Container: c, Class: jobs.Classify(c.Image, c.Name)}
		p.Policy = s.Store.ContainerPolicy(tg.ID, c.Name, c.Image)
		if checks.IsProxy(c) {
			p.Class = jobs.ClassProxy
		}
		if p.Self = checks.IsSelf(c); p.Self && !s.Store.ExplicitPolicy(tg.ID, c.Name) {
			p.Policy = jobs.PolicyNever // whatever its container is called
		}
		cp, err := updater.ParseCompose(c.Labels)
		if err == nil {
			err = s.composeSetIt(ctx, tg, c)
		}
		if err != nil {
			p.Manual = err.Error()
			return p, nil
		}
		p.Compose = cp
		p.Commands = cp.UpdateCommands()
		if s.builtHere(tg.ID, c) {
			p.Commands = cp.GitCommands()
		}
		if p.Self {
			p.Commands[len(p.Commands)-1] = cp.SelfUpCommand()
		}
		return p, nil
	}
	return nil, fmt.Errorf("no container named %s on %s", name, tg.Name)
}

// composeSetIt makes sure that the folder and files of a container were written by Docker Compose. A container started
// without it inherits the labels of its image, and an image could name a compose file of its own, which would then be
// started with full rights on the machine. Compose always overwrites these labels, so a value equal to the image's is
// not trusted.
func (s *Scheduler) composeSetIt(ctx context.Context, tg *store.Target, c checks.Container) error {
	image, err := checks.ImageLabels(ctx, s.DockerClient(), tg.Config["url"], c.ImageID)
	if err != nil {
		return fmt.Errorf("Lighthouse could not read the image of this container (%v), so it cannot tell whether its compose labels can be trusted. Allow IMAGES=1 on the Docker socket proxy, or update it manually", err)
	}
	for _, l := range []string{updater.LabelWorkingDir, updater.LabelConfigs} {
		if v := c.Labels[l]; v != "" && v == image[l] {
			return errors.New("the compose folder of this container comes from its image, not from Docker Compose. A harmful image could use that to run commands on the machine, so update it manually")
		}
	}
	return nil
}

// Own is "1" when Lighthouse itself runs on this machine: its own container is in the list. The update of that
// machine may restart Lighthouse, so it goes last.
func (s *Scheduler) Own(ctx context.Context, tg *store.Target) string {
	if tg.Kind != "docker" {
		return ""
	}
	if cs, err := checks.DockerContainers(ctx, s.DockerClient(), tg.Config["url"]); err == nil && slices.ContainsFunc(cs, checks.IsSelf) {
		return "1"
	}
	return ""
}

// Params turns the plan into job parameters, so the job runs exactly what was shown.
func (p *ContainerPlan) Params() map[string]string {
	self := ""
	if p.Self {
		self = "1" // it goes last, see jobs.Order
	}
	return map[string]string{
		"self": self, "container": p.Container.Name, "cid": p.Container.ID, "image": p.Container.Image, "prev_image": p.Container.ImageID,
		"project": p.Compose.Project, "service": p.Compose.Service, "dir": p.Compose.WorkingDir, "files": strings.Join(p.Compose.ConfigFiles, ","),
		"class": string(p.Class), "commands": updater.Lines(p.Commands),
	}
}

// OSPlan is what an OS update on a machine will run.
type OSPlan struct {
	Job      patch.Job
	Mode     patch.Mode
	Commands string
	Helper   bool // the machine has the fixed-script helper, so no root shell is needed
}

// PlanOS builds the hand-off job for an OS update: the same script the patch page arms, with a near-zero delay.
func PlanOS(tg *store.Target, reboot patch.Reboot, id string) (*OSPlan, error) {
	if reboot == "" {
		reboot = patch.RebootNever
	}
	mode := patch.Debian
	if tg.Kind == "proxmox" {
		mode = patch.Proxmox
	}
	pj := patch.Job{ID: id, Mode: mode, Delay: 5 * time.Second, Reboot: reboot, Now: true}
	if mode == patch.Proxmox && reboot != patch.RebootNever {
		pj.RebootGap = 10 * time.Minute
	}
	if err := pj.Validate(0); err != nil {
		return nil, err
	}
	if tg.Config["helper"] == "1" {
		if mode == patch.Proxmox && reboot != patch.RebootNever {
			return nil, errors.New("with the helper, reboot a Proxmox host yourself")
		}
		argv := []string{"sudo", "-n", "--", updater.HelperPath, id, "5", string(mode), string(reboot)}
		return &OSPlan{Job: pj, Mode: mode, Helper: true, Commands: updater.Shell(argv) + "\n\n# the helper on the machine contains this fixed script and nothing else; it arms a one-shot timer for it:\n" + pj.Script()}, nil
	}
	cmds := pj.Script()
	if mode == patch.Proxmox && reboot != patch.RebootNever {
		cmds += "\n---- second timer, " + pj.RebootGap.String() + " later ----\n" + pj.RebootScript()
	}
	return &OSPlan{Job: pj, Mode: mode, Commands: "# arms a one-shot systemd timer on the machine, which runs this script as root in 5 seconds:\n" + cmds}, nil
}

// PlanSystem is the parameters of a job that updates a machine, or Home Assistant. items is what the last check found.
func PlanSystem(tg *store.Target, reboot patch.Reboot, id string, items []string) (map[string]string, error) {
	if tg.Kind == "homeassistant" {
		return haParams(items), nil
	}
	p, err := PlanOS(tg, reboot, id)
	if err != nil {
		return nil, err
	}
	return map[string]string{"job_id": p.Job.ID, "reboot": string(p.Job.Reboot), "commands": p.Commands, "target_name": tg.Name, "mode": string(p.Mode)}, nil
}

// ErrBusyText is shown when a second update is started while one is running.
const ErrBusyText = "Another job is running. Lighthouse runs one job at a time. Open it from the Jobs page, wait for it to finish, then try again."
