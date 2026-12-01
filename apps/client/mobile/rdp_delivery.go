package mobile

import "net/http"

func (c *Core) handleRDPCopyDelivery(w http.ResponseWriter, r *http.Request, ticket, offer, action string) {
	_, agent, id, err := c.rdpCopyAgent(ticket)
	if err != nil {
		writeError(w, 409, "remote file session unavailable")
		return
	}
	op := "save"
	if action == "rdp_copy_delivery_status" {
		op = "save_status"
	}
	if action == "rdp_copy_delivery_cancel" {
		op = "save_cancel"
	}
	if op != "save" && offer == "" {
		writeError(w, 400, "delivery offer required")
		return
	}
	status, err := agent.CopyDeliver(r.Context(), id, op, offer)
	if err != nil {
		writeError(w, 409, "remote download unavailable; reconnect after updating both clients")
		return
	}
	writeJSON(w, 200, status)
}
