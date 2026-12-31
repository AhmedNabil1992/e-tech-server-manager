package node

import (
	"net/http"
	"strings"

	"servergate/internal/httpx"
)

// monitorOnly is enforced at the agent (not just the panel). Alert settings
// are the sole remote write allowed, since the core distributes thresholds.
// The Docker read-only transport separately protects against future handlers
// or background jobs accidentally making mutating Engine API calls.
func monitorOnly(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPut && r.URL.Path == "/alerts/settings" {
			next.ServeHTTP(w, r)
			return
		}
		read := r.Method == http.MethodGet || r.Method == http.MethodHead
		// These GET handlers may execute commands or create helper containers.
		helper := r.URL.Path == "/pm2" || strings.HasPrefix(r.URL.Path, "/compose/") ||
			strings.HasPrefix(r.URL.Path, "/nginx/")
		if !read || helper {
			httpx.WriteErr(w, http.StatusForbidden, "monitor-only agent: this operation is disabled on the managed server")
			return
		}
		next.ServeHTTP(w, r)
	})
}
