package web

import (
	"bufio"
	"context"
	"net/http"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/faithbhasi/homelab-dashboard/internal/jobs"
)

func (h *harness) streamJob(state jobs.State) *jobs.Job {
	tid, _ := h.st.CreateTarget("VM"+itoa(time.Now().UnixNano()), "docker", map[string]string{"url": "http://proxy"})
	j := &jobs.Job{Name: "Update web", Kind: jobs.KindContainer, TargetID: tid, Action: "update", Subject: "web", Label: "Update web", Trust: jobs.TrustManual,
		State: state, When: jobs.When{Mode: jobs.ModeNow}, Params: map[string]string{}}
	h.st.SaveJob(j)
	return j
}

// open starts a stream and returns the response and a channel of its lines.
func (h *harness) openStream(ctx context.Context, path string, hdr map[string]string) (*http.Response, <-chan string) {
	h.t.Helper()
	req, _ := http.NewRequestWithContext(ctx, "GET", h.ts.URL+path, nil)
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	resp, err := h.c.Do(req)
	if err != nil {
		h.t.Fatal(err)
	}
	ch := make(chan string, 256)
	go func() {
		defer close(ch)
		sc := bufio.NewScanner(resp.Body)
		for sc.Scan() {
			ch <- sc.Text()
		}
	}()
	return resp, ch
}

func waitLine(t *testing.T, ch <-chan string, contains string) {
	t.Helper()
	deadline := time.After(5 * time.Second)
	for {
		select {
		case l, ok := <-ch:
			if !ok {
				t.Fatalf("the stream closed before %q arrived", contains)
			}
			if strings.Contains(l, contains) {
				return
			}
		case <-deadline:
			t.Fatalf("timed out waiting for %q", contains)
		}
	}
}

func TestStreamSendsLinesInOrderAndClosesWhenTheJobIsOver(t *testing.T) {
	h := newHarness(t)
	h.login()
	j := h.streamJob(jobs.Done)
	h.st.AddLog(j.ID, "info", "first")
	h.st.AddLog(j.ID, "out", "second")
	code, body, _ := h.get("/jobs/" + itoa(j.ID) + "/stream")
	if code != 200 {
		t.Fatalf("stream: %d", code)
	}
	i1, i2, st, end := strings.Index(body, "first"), strings.Index(body, "second"), strings.Index(body, "event: state"), strings.Index(body, "event: end")
	if i1 < 0 || i2 < i1 || st < 0 || end < i2 {
		t.Fatalf("lines or events out of order:\n%s", body)
	}
	if !strings.Contains(body, "id: 1\nevent: log") || !strings.Contains(body, "id: 2\nevent: log") {
		t.Fatalf("every line must carry its number as the event id:\n%s", body)
	}
}

func TestStreamResumesAfterLastEventID(t *testing.T) {
	h := newHarness(t)
	h.login()
	j := h.streamJob(jobs.Done)
	for _, l := range []string{"one", "two", "three"} {
		h.st.AddLog(j.ID, "out", l)
	}
	ls, _ := h.st.JobLog(j.ID, 0)
	resp, ch := h.openStream(context.Background(), "/jobs/"+itoa(j.ID)+"/stream", map[string]string{"Last-Event-ID": itoa(ls[0].ID)})
	defer resp.Body.Close()
	var all []string
	for l := range ch {
		all = append(all, l)
	}
	body := strings.Join(all, "\n")
	if strings.Contains(body, `"line":"one"`) || !strings.Contains(body, `"line":"two"`) || !strings.Contains(body, `"line":"three"`) {
		t.Fatalf("a reconnect must get only what it missed:\n%s", body)
	}
}

func TestStreamIsLiveRedactsAndLeavesNothingRunning(t *testing.T) {
	h := newHarness(t)
	h.login()
	j := h.streamJob(jobs.Running)
	before := runtime.NumGoroutine()
	ctx, cancel := context.WithCancel(context.Background())
	resp, ch := h.openStream(ctx, "/jobs/"+itoa(j.ID)+"/stream", nil)
	if ct := resp.Header.Get("Content-Type"); ct != "text/event-stream" {
		t.Fatalf("content type %q", ct)
	}
	waitLine(t, ch, `"state":"running"`)
	h.st.AddLog(j.ID, "out", "Unpacking libc6")
	waitLine(t, ch, "Unpacking libc6") // appears with no navigation: it is the same open response
	h.st.AddLog(j.ID, "out", "login password=hunter2 ok")
	got := ""
	for l := range ch {
		if strings.Contains(l, "login") {
			got = l
			break
		}
	}
	if got == "" || strings.Contains(got, "hunter2") {
		t.Fatalf("a secret must be redacted before it is sent: %q", got)
	}
	j.State = jobs.Done
	h.st.SaveJob(j)
	waitLine(t, ch, "event: end") // the stream closes by itself at the end of the job
	resp.Body.Close()
	cancel()
	for i := 0; i < 100 && runtime.NumGoroutine() > before+2; i++ {
		time.Sleep(20 * time.Millisecond)
	}
	if n := runtime.NumGoroutine(); n > before+2 {
		t.Fatalf("goroutines leaked: %d before, %d after", before, n)
	}
}

func TestStreamStopsWhenTheBrowserLeaves(t *testing.T) {
	h := newHarness(t)
	h.login()
	j := h.streamJob(jobs.Running)
	before := runtime.NumGoroutine()
	for i := 0; i < 5; i++ {
		ctx, cancel := context.WithCancel(context.Background())
		resp, ch := h.openStream(ctx, "/jobs/"+itoa(j.ID)+"/stream", nil)
		waitLine(t, ch, "event: state")
		cancel()
		resp.Body.Close()
	}
	for i := 0; i < 150 && runtime.NumGoroutine() > before+2; i++ {
		time.Sleep(20 * time.Millisecond)
	}
	if n := runtime.NumGoroutine(); n > before+2 {
		t.Fatalf("goroutines leaked after the browser left: %d before, %d after", before, n)
	}
}

func TestStreamNeedsASessionAndTheCSPAllowsOnlySelf(t *testing.T) {
	h := newHarness(t)
	h.login()
	j := h.streamJob(jobs.Done)
	resp, err := h.c.Get(h.ts.URL + "/jobs/" + itoa(j.ID) + "/stream")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	csp := resp.Header.Get("Content-Security-Policy")
	if !strings.Contains(csp, "connect-src 'self';") || strings.Count(csp, "connect-src") != 1 {
		t.Fatalf("CSP must allow connect-src 'self': %s", csp)
	}
	if c, _, _ := h.get("/jobs/999999/stream"); c != 404 {
		t.Fatalf("a missing job: %d", c)
	}
	// a browser with no session
	anon := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	r2, err := anon.Get(h.ts.URL + "/jobs/" + itoa(j.ID) + "/stream")
	if err != nil {
		t.Fatal(err)
	}
	defer r2.Body.Close()
	if r2.StatusCode == 200 || strings.Contains(r2.Header.Get("Content-Type"), "event-stream") {
		t.Fatalf("an unauthenticated stream was served: %d", r2.StatusCode)
	}
}

func TestJobPageStreamsInsteadOfReloading(t *testing.T) {
	h := newHarness(t)
	h.login()
	j := h.streamJob(jobs.Running)
	h.st.AddLog(j.ID, "info", "Pulling")
	_, body, _ := h.get("/jobs/" + itoa(j.ID))
	if !strings.Contains(body, `data-stream="/jobs/`+itoa(j.ID)+`/stream?after=1"`) || !strings.Contains(body, "/static/livelog.js") {
		t.Fatal("the live page must load the stream script and know where the log stands")
	}
	if strings.Contains(strings.ReplaceAll(body, `<noscript><meta http-equiv="refresh" content="3"></noscript>`, ""), `http-equiv="refresh"`) {
		t.Fatal("only the no-JavaScript fallback may reload the page")
	}
	j.State = jobs.Done
	h.st.SaveJob(j)
	_, body, _ = h.get("/jobs/" + itoa(j.ID))
	if strings.Contains(body, "data-stream") || strings.Contains(body, "http-equiv") {
		t.Fatal("a finished job is a plain page")
	}
}
