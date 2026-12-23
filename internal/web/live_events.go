package web

import (
	"fmt"
	"net/http"
	"time"
)

// GET /live/events is how an open page learns that something changed (a check started or finished, a result or
// a live reading came in, a job moved), so livepage.js can fetch the page again and swap in only what is different.
// The page itself is never reloaded. The stream says nothing about what changed, so it carries no data to leak.
func (s *Server) registerLiveRoute() {
	s.mux.HandleFunc("GET /live/events", s.protected(s.liveEvents))
}

const liveTick = time.Second

func (s *Server) liveSignature() string {
	return fmt.Sprintf("%v|%d|%s", s.busy(), s.Runner.LastScan().Unix(), s.Store.ChangeStamp())
}

func (s *Server) liveEvents(w http.ResponseWriter, r *http.Request, ses *Sess) {
	fl, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "Streaming is not supported here.", http.StatusInternalServerError)
		return
	}
	rc := http.NewResponseController(w)
	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-store")
	h.Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	write := func(format string, a ...any) bool {
		rc.SetWriteDeadline(time.Now().Add(20 * time.Second))
		if _, err := fmt.Fprintf(w, format, a...); err != nil {
			return false
		}
		fl.Flush()
		return true
	}
	last := s.liveSignature() // taken before the first byte goes out: whatever changes after the client sees "retry" is announced
	if !write("retry: 3000\n\n") {
		return
	}
	tick := time.NewTicker(liveTick)
	defer tick.Stop()
	quiet := 0
	for {
		select {
		case <-r.Context().Done():
			return
		case <-tick.C:
			if !s.stillIn(ses) {
				return
			}
			if sig := s.liveSignature(); sig != last {
				last, quiet = sig, 0
				if !write("event: change\ndata: {}\n\n") {
					return
				}
				continue
			}
			if quiet++; quiet >= 15 {
				quiet = 0
				if !write(": keepalive\n\n") {
					return
				}
			}
		}
	}
}
