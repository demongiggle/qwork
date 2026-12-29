package server

import "net/http"

// Keep document and worker policies separate. Workers use their own response
// headers. Only the Office worker needs WebAssembly for spreadsheet formulas.
const (
	pagePolicy = "default-src 'none'; base-uri 'none'; object-src 'none'; frame-ancestors 'none'; form-action 'none'; " +
		"script-src 'self'; worker-src 'self'; frame-src 'self'; connect-src 'self' blob:; " +
		"style-src 'self' 'unsafe-inline'; font-src 'self'; img-src 'self' data: blob:; media-src 'self' blob:"
	workerPolicy = "default-src 'none'; base-uri 'none'; frame-ancestors 'none'; connect-src 'self'; script-src 'self'"
	widgetPolicy = "sandbox allow-scripts; default-src 'none'; base-uri 'none'; frame-ancestors 'self'; form-action 'none'; " +
		"img-src data:; style-src 'unsafe-inline'; script-src 'unsafe-inline'"
)

func withPolicy(policy string, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Security-Policy", policy)
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-DNS-Prefetch-Control", "off")
		w.Header().Set("Referrer-Policy", "no-referrer")
		next(w, r)
	}
}

// Any same-origin script can be requested as a worker entry point.
func setScriptPolicy(w http.ResponseWriter, name string) {
	policy := workerPolicy
	if name == "web/office-worker.js" {
		policy += " 'wasm-unsafe-eval'"
	}
	w.Header().Set("Content-Security-Policy", policy)
	w.Header().Set("X-Content-Type-Options", "nosniff")
}
