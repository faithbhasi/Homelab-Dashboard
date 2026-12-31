package notify

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// A connection that breaks makes net/http name the whole address, which can hold a token. It must not reach the log.
func TestSendErrorNeverNamesTheAddress(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, _, _ := w.(http.Hijacker).Hijack()
		c.(*net.TCPConn).Close()
	}))
	defer srv.Close()
	host := strings.TrimPrefix(srv.URL, "http://")
	err := Send(context.Background(), "generic+http://"+host+"/hook/s3cret-token?template=json", "t", "m")
	if err == nil {
		t.Fatal("the broken connection must be an error")
	}
	if strings.Contains(err.Error(), "s3cret-token") || strings.Contains(err.Error(), host) {
		t.Errorf("leaked: %v", err)
	}
	if got := redact(`Post "https://discord.com/api/webhooks/1/tok": dial tcp: no such host`, "discord://tok@1"); got != `Post "<url>": dial tcp: no such host` {
		t.Errorf("got %s", got)
	}
}
