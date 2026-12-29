package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"time"

	"server-monitor/backend/ws"
	"server-monitor/shared"
)

func (s *Server) HandleServerTraffic(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	id, err := strconv.Atoi(r.PathValue("id"))
	if err != nil || id <= 0 {
		writeErr(w, 400, "invalid server id")
		return
	}
	period := r.URL.Query().Get("period")
	if period == "" {
		period = "5m"
	}
	if shared.TrafficWindow(period) == 0 {
		writeErr(w, 400, "invalid traffic period")
		return
	}

	if !s.hub.IsConnected(id) {
		writeJSON(w, 200, shared.TrafficSnapshot{Status: "offline"})
		return
	}
	response, err := s.hub.SendRequest(r.Context(), id, shared.Envelope{Type: shared.MsgGetTraffic, Payload: period}, 4*time.Second)
	if errors.Is(err, ws.ErrTrafficUnsupported) {
		writeJSON(w, 200, shared.TrafficSnapshot{Status: "upgrade"})
		return
	}
	if err != nil || response.Type != shared.MsgTrafficResult {
		writeErr(w, 502, "traffic agent unavailable")
		return
	}
	var snapshot shared.TrafficSnapshot
	b, err := json.Marshal(response.Payload)
	if err != nil || json.Unmarshal(b, &snapshot) != nil || snapshot.Status == "" {
		writeErr(w, 502, "invalid traffic response")
		return
	}
	writeJSON(w, 200, snapshot)
}
