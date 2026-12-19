package web

import (
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/faithbhasi/homelab-dashboard/internal/auth"
)

// pwClient is a browser that has passed the password step and waits at the second check.
func (h *harness) pwClient() (*http.Client, string) {
	h.t.Helper()
	jar, _ := cookiejar.New(nil)
	c := &http.Client{Jar: jar, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := c.PostForm(h.ts.URL+"/login", url.Values{"username": {"admin"}, "password": {goodPW}})
	if err != nil || resp.StatusCode != 303 {
		h.t.Fatalf("password step: %v %v", err, resp)
	}
	resp.Body.Close()
	resp, err = c.Get(h.ts.URL + "/login/second")
	if err != nil {
		h.t.Fatal(err)
	}
	defer resp.Body.Close()
	buf := new(strings.Builder)
	b := make([]byte, 4096)
	for {
		n, e := resp.Body.Read(b)
		buf.Write(b[:n])
		if e != nil {
			break
		}
	}
	m := csrfRe.FindStringSubmatch(buf.String())
	if m == nil {
		h.t.Fatal("no csrf token on the second-check page")
	}
	return c, m[1]
}

// race submits one code per client at the same moment and counts how many were let in.
func (h *harness) race(clients []*http.Client, toks, codes []string) (ok int) {
	var wg sync.WaitGroup
	var mu sync.Mutex
	start := make(chan struct{})
	for i := range clients {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			resp, err := clients[i].PostForm(h.ts.URL+"/login/second", url.Values{"csrf": {toks[i]}, "code": {codes[i]}})
			if err != nil {
				return
			}
			resp.Body.Close()
			if resp.StatusCode == 303 && resp.Header.Get("Location") == "/" {
				mu.Lock()
				ok++
				mu.Unlock()
			}
		}(i)
	}
	close(start)
	wg.Wait()
	return ok
}

func TestSameSecondCodeCannotBeSpentTwiceAtOnce(t *testing.T) {
	h := newHarness(t)
	sec, backups := h.setupAdmin()
	const n = 8
	var cs []*http.Client
	var toks []string
	for i := 0; i < n; i++ {
		c, tok := h.pwClient()
		cs, toks = append(cs, c), append(toks, tok)
	}
	totp := auth.TOTP(sec, time.Now().Unix()+30, 6)
	same := make([]string, n)
	for i := range same {
		same[i] = totp
	}
	if got := h.race(cs, toks, same); got != 1 {
		t.Fatalf("one authenticator code signed %d browsers in", got)
	}
	// the same for a backup code
	cs, toks = nil, nil
	for i := 0; i < n; i++ {
		c, tok := h.pwClient()
		cs, toks = append(cs, c), append(toks, tok)
	}
	for i := range same {
		same[i] = backups[0]
	}
	if got := h.race(cs, toks, same); got != 1 {
		t.Fatalf("one backup code signed %d browsers in", got)
	}
}

func TestTwoBackupCodesUsedAtOnceBothStayUsed(t *testing.T) {
	h := newHarness(t)
	_, backups := h.setupAdmin()
	c1, t1 := h.pwClient()
	c2, t2 := h.pwClient()
	if got := h.race([]*http.Client{c1, c2}, []string{t1, t2}, []string{backups[0], backups[1]}); got != 2 {
		t.Fatalf("both different codes are valid, %d got in", got)
	}
	u, _ := h.st.UserByName("admin")
	if len(u.BackupHashes) != len(backups)-2 {
		t.Fatalf("%d codes left, want %d: a used code came back", len(u.BackupHashes), len(backups)-2)
	}
}

func TestClientIPTrustsOnlyTheProxysEntry(t *testing.T) {
	s := &Server{TrustProxy: true}
	r, _ := http.NewRequest("GET", "/", nil)
	r.RemoteAddr = "10.0.0.2:5555"
	r.Header.Set("X-Forwarded-For", "6.6.6.6, 203.0.113.9")
	if ip := s.clientIP(r); ip != "203.0.113.9" {
		t.Fatalf("a client-supplied entry was trusted: %s", ip)
	}
	s.TrustProxy = false
	if ip := s.clientIP(r); ip != "10.0.0.2" {
		t.Fatalf("header must be ignored without the setting: %s", ip)
	}
}
