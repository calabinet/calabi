package adminhttp

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/calabinet/calabi/apps/calabi-coord/internal/core"
	meshproto "github.com/calabinet/calabi/pkg/mesh-proto"
)

// listEndpointNames and endpointNameAction are whose an endpoint's public
// address is (core/domain.go). Global, like the edges: a name is one device's
// across every meshnet of this server.
func (h *handler) listEndpointNames(w http.ResponseWriter, r *http.Request) {
	list, err := h.coord.ListEndpointNames(r.Context())
	if err != nil {
		code := http.StatusInternalServerError
		if errors.Is(err, core.ErrNamesNeedDB) {
			code = http.StatusNotImplemented
		}
		http.Error(w, err.Error(), code)
		return
	}
	writeJSON(w, http.StatusOK, list)
}

func (h *handler) endpointNameAction(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Action   string `json:"action"`
		Name     string `json:"name"`
		Expected string `json:"expected"`
		NodeID   int64  `json:"node_id"`
	}
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&req) != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	var err error
	out := map[string]any{"ok": true}
	switch req.Action {
	case "enforce", "stop-enforcing":
		err = h.coord.EnforceNames(r.Context(), req.Action == "enforce")
	case "confirm-all":
		out["confirmed"], err = h.coord.ConfirmPendingNames(r.Context())
	default:
		err = h.coord.EndpointNameAction(r.Context(), req.Action, req.Name, req.Expected, req.NodeID)
	}
	if err != nil {
		http.Error(w, err.Error(), http.StatusConflict)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

// removeNode deletes a device and says what becomes of its addresses and key.
// Its own route rather than options on DELETE: a coordinator that does not know
// them must fail the request, not delete the device and leave them out.
func (h *handler) removeNode(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ReleaseNames bool `json:"release_names"`
		RevokeKey    bool `json:"revoke_key"`
	}
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&req) != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	h.deleteNodeWith(w, r, core.RemoveNodeOptions{ReleaseNames: req.ReleaseNames, RevokeKey: req.RevokeKey})
}

// EdgeAuthorization serves the edge's side of the endpoint channel
// (meshproto.EndpointCheckPath). Mount on a separate mux, never give the edge
// the operator credential.
func EdgeAuthorization(c *core.Coordinator, logger *slog.Logger) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c.EdgeAsked()
		if r.URL.Query().Get("watch") == "1" {
			watchEndpoints(c, w, r)
			return
		}
		var q meshproto.EndpointChecks
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<20)).Decode(&q) != nil || len(q.Checks) > meshproto.MaxEndpointChecks {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		out := meshproto.EndpointVerdicts{Verdicts: make([]meshproto.EndpointVerdict, len(q.Checks))}
		required, failed := c.DomainsRequired(r.Context())
		if failed == nil {
			out.Enforced = &required
		}
		for i, check := range q.Checks {
			err := c.CheckEndpoint(r.Context(), check)
			switch {
			case err == nil:
				out.Verdicts[i] = meshproto.EndpointAllowed
			case errors.Is(err, core.ErrDomainConflict):
				out.Verdicts[i] = meshproto.EndpointDomainReserved
				var lost *core.NamesLostError
				if errors.As(err, &lost) {
					if out.Lost == nil {
						out.Lost = map[int][]string{}
					}
					out.Lost[i] = lost.Names
				}
			case errors.Is(err, core.ErrPublishDenied):
				out.Verdicts[i] = meshproto.EndpointDenied
			default:
				out.Verdicts[i] = meshproto.EndpointUnknown
				failed = err
			}
		}
		if failed != nil && r.Context().Err() == nil {
			logger.Error("could not check whether devices may publish endpoints; edges keep them until their grants run out", "err", failed)
		}
		writeJSON(w, http.StatusOK, out)
	})
}

func watchEndpoints(c *core.Coordinator, w http.ResponseWriter, r *http.Request) {
	changed, version := c.EndpointChanges.Watch()
	code := http.StatusNoContent
	if r.URL.Query().Get("since") == version {
		select {
		case <-changed:
			_, version = c.EndpointChanges.Watch()
		case <-r.Context().Done():
			return
		case <-time.After(25 * time.Second):
			code = http.StatusNotModified
		}
	}
	w.Header().Set(meshproto.EndpointVersionHeader, version)
	w.WriteHeader(code)
}
