package notify

import (
	"errors"
	"fmt"
	"net/url"
	"sort"
	"strings"

	"github.com/nicholas-fedor/shoutrrr/pkg/services/chat/discord"
	"github.com/nicholas-fedor/shoutrrr/pkg/services/chat/matrix"
	"github.com/nicholas-fedor/shoutrrr/pkg/services/chat/mattermost"
	"github.com/nicholas-fedor/shoutrrr/pkg/services/chat/slack"
	"github.com/nicholas-fedor/shoutrrr/pkg/services/chat/teams"
	"github.com/nicholas-fedor/shoutrrr/pkg/services/chat/telegram"
	"github.com/nicholas-fedor/shoutrrr/pkg/services/email/smtp"
	"github.com/nicholas-fedor/shoutrrr/pkg/services/push/bark"
	"github.com/nicholas-fedor/shoutrrr/pkg/services/push/gotify"
	"github.com/nicholas-fedor/shoutrrr/pkg/services/push/homeassistant"
	"github.com/nicholas-fedor/shoutrrr/pkg/services/push/ntfy"
	"github.com/nicholas-fedor/shoutrrr/pkg/services/push/pushbullet"
	"github.com/nicholas-fedor/shoutrrr/pkg/services/push/pushover"
	"github.com/nicholas-fedor/shoutrrr/pkg/services/specialized/generic"
	"github.com/nicholas-fedor/shoutrrr/pkg/types"
)

// services is the set of Shoutrrr services updmon offers. It is chosen here, rather than
// taking Shoutrrr's complete router, so that the binary links only what it can use. The
// router also links the MQTT service, which drags in a WebSocket library that updmon
// does not need and that carries an open advisory.
var services = map[string]func() types.Service{
	"bark":          func() types.Service { return &bark.Service{} },
	"discord":       func() types.Service { return &discord.Service{} },
	"generic":       func() types.Service { return &generic.Service{} },
	"gotify":        func() types.Service { return &gotify.Service{} },
	"homeassistant": func() types.Service { return &homeassistant.Service{} },
	"matrix":        func() types.Service { return &matrix.Service{} },
	"mattermost":    func() types.Service { return &mattermost.Service{} },
	"ntfy":          func() types.Service { return &ntfy.Service{} },
	"pushbullet":    func() types.Service { return &pushbullet.Service{} },
	"pushover":      func() types.Service { return &pushover.Service{} },
	"slack":         func() types.Service { return &slack.Service{} },
	"smtp":          func() types.Service { return &smtp.Service{} },
	"teams":         func() types.Service { return &teams.Service{} },
	"telegram":      func() types.Service { return &telegram.Service{} },
}

// Supported lists the service names, for help text.
func Supported() []string {
	var n []string
	for k := range services {
		n = append(n, k)
	}
	sort.Strings(n)
	return n
}

type quiet struct{}

func (quiet) Print(...any)          {}
func (quiet) Printf(string, ...any) {}
func (quiet) Println(...any)        {}

// locate builds and initialises the service a Shoutrrr URL points at. Errors never contain the URL.
func locate(rawURL string) (types.Service, error) {
	u, err := url.Parse(rawURL)
	if err != nil {
		return nil, errors.New("the URL cannot be parsed") // parse errors can quote credentials
	}
	scheme := u.Scheme
	if i := strings.Index(scheme, "+"); i > 0 { // custom form, such as generic+https://
		scheme = scheme[:i]
	}
	mk, ok := services[scheme]
	if !ok {
		return nil, fmt.Errorf("unsupported service %q (supported: %s)", scheme, strings.Join(Supported(), ", "))
	}
	svc := mk()
	if u.Scheme != scheme {
		cs, ok := svc.(types.CustomURLService)
		if !ok {
			return nil, fmt.Errorf("%s does not take a custom URL", scheme)
		}
		conv, err := cs.GetServiceURLFromCustom(u)
		if err != nil || conv == nil {
			return nil, fmt.Errorf("%s: the custom URL is not valid", scheme)
		}
		u = conv
	}
	if err := svc.Initialize(u, quiet{}); err != nil {
		return nil, fmt.Errorf("%s: %w", scheme, err)
	}
	return svc, nil
}
