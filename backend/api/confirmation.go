package api

import (
	"net/http"
	"sync"
	"time"

	"server-monitor/backend/auth"
)

type pendingAction struct {
	session   string
	serverID  int
	operation string
	expires   time.Time
}

type confirmations struct {
	mu      sync.Mutex
	pending map[string]pendingAction
}

// An approval is valid for one operation in one session, for one minute.
func (c *confirmations) check(w http.ResponseWriter, r *http.Request, id int, operation, token string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := time.Now()
	session := auth.UserFromContext(r.Context()).ID
	for key, action := range c.pending {
		if !now.Before(action.expires) {
			delete(c.pending, key)
		}
	}
	if token != "" {
		action, ok := c.pending[token]
		delete(c.pending, token)
		if ok && action.session == session && action.serverID == id && action.operation == operation {
			return true
		}
		writeErr(w, 409, "Подтверждение истекло или относится к другой операции. Повторите запрос.")
		return false
	}
	if c.pending == nil {
		c.pending = make(map[string]pendingAction)
	}
	if len(c.pending) >= 1024 {
		writeErr(w, 429, "Слишком много запросов подтверждения")
		return false
	}
	token = randHex(24)
	c.pending[token] = pendingAction{session, id, operation, now.Add(time.Minute)}
	writeJSON(w, 409, map[string]any{"requires_confirmation": true, "confirmation": token, "error": "Подтвердите действие в течение минуты"})
	return false
}
