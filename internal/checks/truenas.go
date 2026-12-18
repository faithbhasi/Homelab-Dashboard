package checks

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"net/http"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

type rpcResp struct {
	ID     int             `json:"id"`
	Result json.RawMessage `json:"result"`
	Error  *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

func rpc(ctx context.Context, c *websocket.Conn, id int, method string, params []any) (json.RawMessage, error) {
	if err := wsjson.Write(ctx, c, map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": params}); err != nil {
		return nil, err
	}
	for {
		var r rpcResp
		if err := wsjson.Read(ctx, c, &r); err != nil {
			return nil, err
		}
		if r.ID != id { // ignore pushed events
			continue
		}
		if r.Error != nil {
			return nil, fmt.Errorf("%s: %s", method, r.Error.Message)
		}
		return r.Result, nil
	}
}

// TrueNAS asks update.status over the JSON-RPC WebSocket (role SYSTEM_UPDATE_READ).
// wsURL looks like wss://10.0.3.10/api/current.
func TrueNAS(ctx context.Context, tlsCfg *tls.Config, wsURL, apiKey string) Result {
	r := Result{System: "truenas", Checked: time.Now()}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	conn, _, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{HTTPClient: HTTPClient(tlsCfg, 0)})
	if err != nil {
		r.Err = err
		return r
	}
	defer conn.CloseNow()
	if res, err := rpc(ctx, conn, 1, "auth.login_with_api_key", []any{apiKey}); err != nil {
		r.Err = err
		return r
	} else if string(res) != "true" {
		r.Err = fmt.Errorf("truenas: API key rejected")
		return r
	}
	raw, err := rpc(ctx, conn, 2, "update.status", nil)
	if err != nil {
		r.Err = err
		return r
	}
	var st struct {
		Code   string
		Status *struct {
			CurrentVersion struct{ Train, Profile string } `json:"current_version"`
			NewVersion     *struct {
				Version         string
				ReleaseNotesURL string `json:"release_notes_url"`
			} `json:"new_version"`
		}
		Error *struct{ Errname, Reason string }
	}
	if err := json.Unmarshal(raw, &st); err != nil {
		r.Err = err
		return r
	}
	switch {
	case st.Code == "ERROR" && st.Error != nil:
		// e.g. ENONET, EREBOOTREQUIRED: a state worth reporting, not a crash
		r.Err = fmt.Errorf("truenas update.status %s: %s", st.Error.Errname, st.Error.Reason)
	case st.Status == nil:
		r.Err = fmt.Errorf("truenas: unexpected update.status shape")
	default:
		r.Installed = st.Status.CurrentVersion.Train
		if nv := st.Status.NewVersion; nv != nil {
			r.Available = nv.Version
			if nv.ReleaseNotesURL != "" {
				r.Notes = append(r.Notes, nv.ReleaseNotesURL)
			}
		}
	}
	if r.Err == nil {
		r.Resources = truenasPools(ctx, conn, &r)
	}
	return r
}

// truenasPools reads pool health and size. A missing role is a note, not a failure.
func truenasPools(ctx context.Context, conn *websocket.Conn, r *Result) []Resource {
	raw, err := rpc(ctx, conn, 3, "pool.query", []any{})
	if err != nil {
		r.Notes = append(r.Notes, "pool health unavailable: "+err.Error())
		return nil
	}
	var pools []struct {
		Name      string
		Status    string
		Healthy   bool
		Size      int64
		Allocated int64
	}
	if json.Unmarshal(raw, &pools) != nil {
		return nil
	}
	var out []Resource
	for _, p := range pools {
		st := p.Status
		if st == "" {
			st = "unknown"
		}
		if !p.Healthy && st == "ONLINE" {
			st = "ONLINE (not healthy)"
		}
		out = append(out, Resource{Name: p.Name, Type: "pool", Status: st, DiskUsed: p.Allocated, DiskMax: p.Size})
	}
	return out
}

var _ = http.StatusOK
