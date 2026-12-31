// Package notify sends alerts through Shoutrrr: Home Assistant (webhook or
// notify action), SMTP email, ntfy, Gotify, Telegram, Discord, Pushover, webhooks.
package notify

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/nicholas-fedor/shoutrrr/pkg/types"
)

// Send delivers one message to one Shoutrrr URL. The URL may hold secrets and is
// never included in the returned error.
func Send(ctx context.Context, rawURL, title, message string) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	svc, err := locate(rawURL)
	if err == nil {
		params := types.Params{"title": title}
		if cs, ok := svc.(types.ContextSender); ok {
			err = cs.SendContext(ctx, message, &params)
		} else {
			done := make(chan error, 1)
			go func() { done <- svc.Send(message, &params) }()
			select {
			case err = <-done:
			case <-ctx.Done():
				err = ctx.Err()
			}
		}
	}
	if err != nil {
		return fmt.Errorf("%s: %s", Scheme(rawURL), redact(err.Error(), rawURL))
	}
	return nil
}

// Scheme returns the service name of a Shoutrrr URL, for display ("ntfy", "smtp").
func Scheme(rawURL string) string {
	if i := strings.Index(rawURL, "://"); i > 0 {
		return rawURL[:i]
	}
	return "unknown"
}

// a service turns its URL into a web address of its own, and net/http names that one, token included
var webAddr = regexp.MustCompile(`https?://[^\s"]+`)

// redact removes the URL (and so its tokens) from an error message.
func redact(msg, rawURL string) string {
	msg = strings.ReplaceAll(msg, rawURL, "<url>")
	if i := strings.Index(rawURL, "://"); i > 0 {
		rest := rawURL[i+3:]
		if rest != "" {
			msg = strings.ReplaceAll(msg, rest, "<url>")
		}
	}
	return webAddr.ReplaceAllString(msg, "<url>")
}

// Item is one system's contribution to a digest.
type Item struct {
	ID     int64 // the system's id, so a failed delivery can be undone per system
	System string
	Kind   string
	Lines  []string // new pending updates, or all of them in a weekly digest
	Failed string   // non-empty: the check itself failed
	Link   string   // where to go about it: the update dialog, or the system for a failed check (empty without an external URL)
}

// Digest builds one short message. Push services truncate long text, so it is
// capped. It returns "" when there is nothing to say.
func Digest(items []Item, weekly bool) (title, body string) {
	var n, fails int
	var b strings.Builder
	for _, it := range items {
		switch {
		case it.Failed != "":
			fails++
			fmt.Fprintf(&b, "! %s (%s): check failed: %s\n", it.System, it.Kind, short(it.Failed, 140))
			if it.Link != "" {
				fmt.Fprintf(&b, "  Open: %s\n", it.Link)
			}
		case len(it.Lines) > 0:
			n += len(it.Lines)
			fmt.Fprintf(&b, "%s (%s):\n", it.System, it.Kind)
			for i, l := range it.Lines {
				if i == 6 {
					fmt.Fprintf(&b, "  ...and %d more\n", len(it.Lines)-6)
					break
				}
				fmt.Fprintf(&b, "  - %s\n", short(l, 120))
			}
			if it.Link != "" {
				fmt.Fprintf(&b, "  Update: %s\n", it.Link)
			}
		}
	}
	if n == 0 && fails == 0 {
		return "", ""
	}
	switch {
	case weekly && fails == 0:
		title = fmt.Sprintf("Lighthouse weekly: %d updates waiting", n)
	case n > 0 && fails > 0:
		title = fmt.Sprintf("Lighthouse: %d new updates, %d checks failed", n, fails)
	case n > 0:
		title = fmt.Sprintf("Lighthouse: %d new updates", n)
	default:
		title = fmt.Sprintf("Lighthouse: %d checks failed", fails)
	}
	body = strings.TrimSpace(b.String())
	if len(body) > 1500 {
		body = Cut(body, 1500) + "\n..."
	}
	return title, body
}

func short(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if len(s) > n {
		return Cut(s, n-len("…")) + "…"
	}
	return s
}

// Cut shortens s to at most n bytes without splitting a character: a half character is invalid
// UTF-8, which several services refuse, and a refused alert would be retried and refused again.
func Cut(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

// Validate checks that rawURL is a well-formed Shoutrrr URL for a known service,
// without sending anything.
func Validate(rawURL string) error {
	if _, err := locate(rawURL); err != nil {
		return fmt.Errorf("%s: %s", Scheme(rawURL), redact(err.Error(), rawURL))
	}
	return nil
}
