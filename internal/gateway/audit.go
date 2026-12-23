package gateway

import (
	"math"
	"net/http"
	"strconv"

	"github.com/linlay/error-hub-server/internal/platform"
)

func (h *Hub) audit(w http.ResponseWriter, r *http.Request) {
	if !admin(w, r) {
		return
	}
	before := int64(math.MaxInt64)
	if raw := r.URL.Query().Get("before"); raw != "" {
		n, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || n < 1 {
			writeError(w, 400, "Invalid cursor")
			return
		}
		before = n
	}
	entries, err := platform.Entries(r.Context(), h.reader, before)
	if err != nil {
		storageFailure(w)
		return
	}
	writeJSON(w, 200, map[string]any{"items": entries[:min(50, len(entries))], "more": len(entries) > 50})
}
