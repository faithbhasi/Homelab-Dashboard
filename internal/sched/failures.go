package sched

import "strings"

// Plain turns the error of an SSH connection or a remote command into words a person can act on. It is
// what the job, the update dialog, the Jobs table and the alert show. Anything it does not know comes
// back unchanged, so no detail is lost.
func Plain(err error) string {
	if err == nil {
		return ""
	}
	m := err.Error()
	l := strings.ToLower(m)
	switch {
	case strings.Contains(l, "host key") && (strings.Contains(l, "mismatch") || strings.Contains(l, "changed") || strings.Contains(l, "knownhosts")):
		return "the host key changed: this is not the machine Lighthouse pinned. Check the machine before trusting it, then scan its host key again in the update settings (" + m + ")"
	case strings.Contains(l, "unable to authenticate") || strings.Contains(l, "no supported methods remain") || strings.Contains(l, "permission denied (publickey"):
		return "login refused: the machine did not accept this user, password or key (" + m + ")"
	case strings.Contains(l, "a password is required") || strings.Contains(l, "sudo: a terminal is required") || strings.Contains(l, "sudo: no tty") || strings.Contains(l, "may not run sudo"):
		return "sudo asked for a password: add the sudoers rule shown in the system's update settings, or use a user that may run sudo (" + m + ")"
	case strings.Contains(l, "helper") && (strings.Contains(l, "not installed") || strings.Contains(l, "no such file")):
		return "the helper is not installed on the machine: install it from the system's update settings (" + m + ")"
	case strings.Contains(l, "connection refused"):
		return "the machine refused the connection: is SSH running and the address right? (" + m + ")"
	case strings.Contains(l, "i/o timeout") || strings.Contains(l, "no route to host") || strings.Contains(l, "network is unreachable"):
		return "the machine could not be reached: check the address and the firewall (" + m + ")"
	}
	return m
}
