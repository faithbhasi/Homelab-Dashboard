package web

import "github.com/faithbhasi/homelab-dashboard/internal/store"

// Switches and stand-ins for the update modes and the Update now actions. The pages draw their forms
// only when these are on, so nothing posts to a route that does not exist yet. The Update now work
// turns them on and replaces the stand-ins with the real mode and policy lookups.
const (
	applyEnabled     = false // the "Apply to selected" bar and the Update now buttons on Systems. Updating lives on Overview and Automation > Patching & updates, so Systems stays uncluttered.
	modesEnabled     = false // the mode and container policy forms in the drawer
	updateNowEnabled = true  // Update now on the Overview and in the Patching & updates view
)

var modeLabels = map[string]string{"notify": "Notify only", "manual": "Manual", "armed": "Armed", "scheduled": "Scheduled"}

// modeOf is the update mode of a system. Every system starts as Notify only.
func (s *Server) modeOf(t *store.Target) string {
	return string(t.Mode())
}
