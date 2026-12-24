package middleware

import "net/http"

// NoStore marks responses as non-cacheable by browsers and intermediary proxies.
// Apply to time-critical routes (e.g., live market prices and dashboard metrics)
// so stale snapshots are never served from HTTP caches.
func NoStore(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Pragma", "no-cache")
		next.ServeHTTP(w, r)
	})
}
