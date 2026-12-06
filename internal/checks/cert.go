package checks

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"fmt"
	"net"
	"net/url"
	"time"
)

// CertNote dials the URL's host over TLS and returns a warning when the
// certificate expires within warnDays, or "" when it is fine or not applicable.
func CertNote(ctx context.Context, rawURL string, warnDays int) string {
	u, err := url.Parse(rawURL)
	if err != nil || (u.Scheme != "https" && u.Scheme != "wss") {
		return ""
	}
	host := u.Host
	if u.Port() == "" {
		host = net.JoinHostPort(u.Hostname(), "443")
	}
	d := tls.Dialer{NetDialer: &net.Dialer{Timeout: 8 * time.Second}, Config: &tls.Config{InsecureSkipVerify: true}} // reading the date only
	conn, err := d.DialContext(ctx, "tcp", host)
	if err != nil {
		return ""
	}
	defer conn.Close()
	certs := conn.(*tls.Conn).ConnectionState().PeerCertificates
	if len(certs) == 0 {
		return ""
	}
	left := time.Until(certs[0].NotAfter)
	switch {
	case left < 0:
		return fmt.Sprintf("certificate for %s expired %d days ago", u.Hostname(), int(-left.Hours()/24))
	case left < time.Duration(warnDays)*24*time.Hour:
		return fmt.Sprintf("certificate for %s expires in %d days", u.Hostname(), int(left.Hours()/24))
	}
	return ""
}

// ScanCert connects only to read the server certificate's SHA-256 fingerprint
// (hex, as PinnedTLS expects) for trust-on-first-use in the setup wizard.
func ScanCert(ctx context.Context, hostPort string) (fingerprintHex, subject string, notAfter time.Time, err error) {
	d := tls.Dialer{NetDialer: &net.Dialer{Timeout: 8 * time.Second}, Config: &tls.Config{InsecureSkipVerify: true}}
	conn, err := d.DialContext(ctx, "tcp", hostPort)
	if err != nil {
		return "", "", time.Time{}, err
	}
	defer conn.Close()
	certs := conn.(*tls.Conn).ConnectionState().PeerCertificates
	if len(certs) == 0 {
		return "", "", time.Time{}, fmt.Errorf("%s presented no certificate", hostPort)
	}
	sum := sha256.Sum256(certs[0].Raw)
	return hex.EncodeToString(sum[:]), certs[0].Subject.String(), certs[0].NotAfter, nil
}
