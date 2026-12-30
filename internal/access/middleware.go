package access

import (
	"context"
	"crypto/subtle"
	"net/http"
	"strings"

	"github.com/InstaRobot/search-stat/internal/config"
	"github.com/InstaRobot/search-stat/internal/ops"
)

type agentKey struct{}

// AgentID returns the authenticated agent's ID or an empty string without authentication.
func AgentID(ctx context.Context) string {
	id, _ := ctx.Value(agentKey{}).(string)
	return id
}

// Middleware protects the MCP handler using the configuration loaded at startup.
func Middleware(cfg *config.Config, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		origins := r.Header.Values("Origin")
		if len(origins) > 1 || (len(origins) == 1 && !cfg.AllowedOrigins[origins[0]]) {
			http.Error(w, "Forbidden", http.StatusForbidden)
			return
		}
		id := authenticate(r.Header.Values("Authorization"), cfg.Agents)
		if id == "" {
			w.Header().Set("WWW-Authenticate", "Bearer")
			http.Error(w, "Unauthorized", http.StatusUnauthorized)
			return
		}
		for i, a := range cfg.Agents {
			if a.ID == id {
				ops.Agent(r.Context(), i+1)
				break
			}
		}
		req := r.WithContext(context.WithValue(r.Context(), agentKey{}, id))
		req.Header = r.Header.Clone()
		req.Header.Del("Authorization")
		next.ServeHTTP(w, req)
	})
}

func authenticate(headers []string, agents []config.AccessKey) string {
	if len(headers) != 1 {
		return ""
	}
	scheme, key, _ := strings.Cut(headers[0], " ")
	if !strings.EqualFold(scheme, "Bearer") || key == "" {
		return ""
	}
	var id string
	for _, agent := range agents {
		if subtle.ConstantTimeCompare([]byte(key), []byte(agent.Key)) == 1 {
			id = agent.ID
		}
	}
	return id
}
