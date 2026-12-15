package api

import (
	"errors"
	"net/http"

	"github.com/agent-chat/agent-chat/internal/domain"
	"github.com/agent-chat/agent-chat/internal/updater"
)

// WithUpdater mounts the local update management routes: status, check, apply, and setup handover.
func WithUpdater(u *updater.Manager) RouterOption {
	return func(mux *http.ServeMux) {
		if u == nil {
			return
		}
		mux.HandleFunc("GET /api/v1/updates", localOwnerOnly(func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, http.StatusOK, u.Status())
		}))
		mux.HandleFunc("POST /api/v1/updates/check", localOwnerOnly(func(w http.ResponseWriter, r *http.Request) {
			status, err := u.Check(r.Context())
			if err != nil {
				writeUpdateError(w, err, status)
				return
			}
			writeJSON(w, http.StatusOK, status)
		}))
		mux.HandleFunc("POST /api/v1/updates/setup-handover", localOwnerOnly(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Origin") != "" {
				writeAPIError(w, http.StatusForbidden, string(domain.ErrPermissionDenied), "Setup handover cannot be invoked from a browser origin.", "")
				return
			}
			var req struct {
				PID     int    `json:"pid"`
				BuildID string `json:"build_id"`
			}
			if err := decodeJSON(r, &req); err != nil {
				writeDomainError(w, err)
				return
			}
			if err := u.SetupHandover(req.PID, req.BuildID); err != nil {
				writeUpdateError(w, err, u.Status())
				return
			}
			writeJSON(w, http.StatusAccepted, map[string]string{"status": "restarting"})
		}))
		mux.HandleFunc("POST /api/v1/updates/apply", localOwnerOnly(func(w http.ResponseWriter, r *http.Request) {
			var in struct {
				BuildID string `json:"build_id"`
			}
			if err := decodeJSON(r, &in); err != nil {
				writeDomainError(w, err)
				return
			}
			status, err := u.Apply(in.BuildID)
			if err != nil {
				writeUpdateError(w, err, status)
				return
			}
			writeJSON(w, http.StatusAccepted, status)
		}))
	}
}

func localOwnerOnly(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !isLoopbackHost(r.Host) || !isLoopbackHost(r.RemoteAddr) {
			writeAPIError(w, http.StatusForbidden, string(domain.ErrPermissionDenied), "Updates can only be managed from the local machine.", "")
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		next(w, r)
	}
}

func writeUpdateError(w http.ResponseWriter, err error, status updater.Status) {
	code, httpStatus := "UPDATE_SOURCE", http.StatusBadGateway
	switch {
	case errors.Is(err, updater.ErrBusy):
		code, httpStatus = "UPDATE_BUSY", http.StatusConflict
	case errors.Is(err, updater.ErrStale):
		code, httpStatus = "UPDATE_STALE", http.StatusConflict
	case errors.Is(err, updater.ErrNotNewer):
		code, httpStatus = "UPDATE_NOT_NEWER", http.StatusConflict
	case errors.Is(err, updater.ErrUnsupported):
		code, httpStatus = "UPDATE_UNSUPPORTED", http.StatusConflict
	}
	writeJSON(w, httpStatus, map[string]any{
		"error":  map[string]string{"code": code, "message": err.Error()},
		"status": status,
	})
}
