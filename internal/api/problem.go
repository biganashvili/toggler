package api

import (
	"encoding/json"
	"net/http"
)

// WriteProblem writes an RFC 9457 application/problem+json response.
func WriteProblem(w http.ResponseWriter, status int, detail string) {
	writeProblemWith(w, status, detail, nil)
}

// writeProblemWith writes a problem with extension members (RFC 9457 §3.2).
func writeProblemWith(w http.ResponseWriter, status int, detail string, extensions map[string]any) {
	body := map[string]any{}
	for k, v := range extensions {
		body[k] = v
	}
	// The standard members always win over extensions of the same name.
	body["type"], body["title"], body["status"] = "about:blank", http.StatusText(status), status
	if detail != "" {
		body["detail"] = detail
	}
	w.Header().Set("Content-Type", "application/problem+json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
