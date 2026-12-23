package web

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/faithbhasi/homelab-dashboard/internal/jobs"
)

// GET /jobs/{id}/stream sends a job's log as Server-Sent Events, so the page can show it line by line without
// reloading. Each log line is an event whose id is the line's number: after a dropped connection the browser asks
// again with Last-Event-ID and gets only what it missed. A "state" event follows every change of state and an
// "end" event closes the stream once the job is over. Lines are redacted again on the way out.
func (s *Server) registerStreamRoute() {
	s.mux.HandleFunc("GET /jobs/{id}/stream", s.protected(s.jobStream))
}

type streamLine struct {
	T     string `json:"t"`
	Level string `json:"l"`
	Line  string `json:"line"`
}

type streamState struct {
	State string `json:"state"`
	Pill  string `json:"pill"`
	Live  bool   `json:"live"`
	Msg   string `json:"msg,omitempty"`
}

const (
	streamKeepalive = 15 * time.Second
	streamTick      = 500 * time.Millisecond // how often the state is looked at when no line arrives
)

func (s *Server) jobStream(w http.ResponseWriter, r *http.Request, ses *Sess) {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if _, err := s.Store.Job(id); err != nil {
		http.Error(w, "No such job.", http.StatusNotFound)
		return
	}
	fl, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "Streaming is not supported here.", http.StatusInternalServerError)
		return
	}
	var after int64
	if v := r.Header.Get("Last-Event-ID"); v != "" {
		after, _ = strconv.ParseInt(v, 10, 64)
	} else {
		after, _ = strconv.ParseInt(r.URL.Query().Get("after"), 10, 64)
	}
	rc := http.NewResponseController(w)
	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-store")
	h.Set("X-Accel-Buffering", "no") // a reverse proxy must not hold the lines back
	w.WriteHeader(http.StatusOK)
	write := func(format string, a ...any) bool {
		rc.SetWriteDeadline(time.Now().Add(20 * time.Second)) // the server's overall write timeout would end a long job's stream
		if _, err := fmt.Fprintf(w, format, a...); err != nil {
			return false
		}
		fl.Flush()
		return true
	}
	if !write("retry: 2000\n\n") {
		return
	}
	var last streamState
	sent := false
	keep := time.NewTimer(streamKeepalive)
	defer keep.Stop()
	for {
		if !s.stillIn(ses) {
			return
		}
		wake := s.Store.LogWake() // taken before reading, so a line added meanwhile still wakes the next wait
		j, err := s.Store.Job(id)
		if err != nil {
			write("event: end\ndata: {}\n\n")
			return
		}
		lines, _ := s.Store.JobLog(id, after)
		for _, l := range lines {
			b, _ := json.Marshal(streamLine{l.TS.Format("15:04:05"), l.Level, jobs.Redact(l.Line)})
			if !write("id: %d\nevent: log\ndata: %s\n\n", l.ID, b) {
				return
			}
			after = l.ID
		}
		st := streamState{State: string(j.State), Pill: pillFor(j.State), Live: j.State.Live(), Msg: j.LastMsg}
		if !sent || st != last {
			b, _ := json.Marshal(st)
			if !write("event: state\ndata: %s\n\n", b) {
				return
			}
			last, sent = st, true
		}
		if j.State.Terminal() && len(lines) == 0 {
			write("event: end\ndata: {}\n\n")
			return
		}
		if len(lines) > 0 {
			continue // there may be more; read again before waiting
		}
		if !keep.Stop() {
			select {
			case <-keep.C:
			default:
			}
		}
		keep.Reset(streamKeepalive)
		tick := time.NewTimer(streamTick)
	wait:
		for {
			select {
			case <-r.Context().Done():
				tick.Stop()
				return
			case <-wake:
				tick.Stop()
				break wait
			case <-tick.C:
				break wait
			case <-keep.C:
				if !write(": keepalive\n\n") {
					tick.Stop()
					return
				}
				keep.Reset(streamKeepalive)
			}
		}
	}
}
