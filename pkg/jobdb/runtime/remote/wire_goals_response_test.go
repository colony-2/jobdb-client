package remote

import (
	"encoding/json"
	"errors"
	"net/http"
)

func writeGoalError(w http.ResponseWriter, err error) bool {
	for _, entry := range goalErrors {
		if errors.Is(err, entry.err) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(entry.status)
			_ = json.NewEncoder(w).Encode(map[string]string{"code": entry.code, "message": err.Error()})
			return true
		}
	}
	return false
}
