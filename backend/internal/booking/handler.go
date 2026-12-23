package booking

import (
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"strconv"

	"crowdflow-backend/internal/middleware"
	"crowdflow-backend/internal/response"
)

type Handler struct {
	service Service
}

func NewHandler(service Service) *Handler {
	return &Handler{service: service}
}

func (h *Handler) RegisterRoutes(
	mux *http.ServeMux,
	authenticate func(http.Handler) http.Handler,
) {
	mux.Handle("GET /events/{id}/ticket-tiers", http.HandlerFunc(h.handleListTicketTiers))
	mux.Handle("GET /events/{id}/seatmap", http.HandlerFunc(h.handleGetSeatMap))
	mux.Handle("POST /booking/holds", authenticate(http.HandlerFunc(h.handleCreateHold)))
	mux.Handle("GET /booking/holds/{token}", authenticate(http.HandlerFunc(h.handleGetHold)))
	mux.Handle("DELETE /booking/holds/{token}", authenticate(http.HandlerFunc(h.handleReleaseHold)))
}

func (h *Handler) handleListTicketTiers(w http.ResponseWriter, r *http.Request) {
	eventID, err := strconv.Atoi(r.PathValue("id"))
	if err != nil {
		response.Error(w, http.StatusBadRequest, "INVALID_ID", "Event ID must be a valid integer")
		return
	}

	tiers, err := h.service.ListTicketTiers(eventID)
	if err != nil {
		if errors.Is(err, ErrEventNotOnSale) {
			response.Error(w, http.StatusNotFound, "NOT_FOUND", "Event not found")
			return
		}
		response.Error(w, http.StatusInternalServerError, "INTERNAL_ERROR", "Failed to load ticket tiers")
		return
	}
	response.JSON(w, http.StatusOK, tiers)
}

func (h *Handler) handleGetSeatMap(w http.ResponseWriter, r *http.Request) {
	eventID, err := strconv.Atoi(r.PathValue("id"))
	if err != nil {
		response.Error(w, http.StatusBadRequest, "INVALID_ID", "Event ID must be a valid integer")
		return
	}

	seatMap, err := h.service.GetSeatMap(eventID)
	if err != nil {
		if errors.Is(err, ErrEventNotOnSale) {
			response.Error(w, http.StatusNotFound, "NOT_FOUND", "Event not found")
			return
		}
		log.Printf("[GET SEATMAP ERROR] Event %d failed: %v", eventID, err)
		response.Error(w, http.StatusInternalServerError, "INTERNAL_ERROR", "Failed to load seat map")
		return
	}
	response.JSON(w, http.StatusOK, seatMap)
}

func authenticatedUserID(r *http.Request) (int, bool) {
	claims, ok := middleware.GetClaims(r.Context())
	if !ok {
		return 0, false
	}
	userID, err := strconv.Atoi(claims.UserID)
	if err != nil || userID <= 0 {
		return 0, false
	}
	return userID, true
}

func (h *Handler) handleCreateHold(w http.ResponseWriter, r *http.Request) {
	userID, ok := authenticatedUserID(r)
	if !ok {
		response.Error(w, http.StatusUnauthorized, "UNAUTHORIZED", "User is not authenticated")
		return
	}

	var req HoldRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		response.Error(w, http.StatusBadRequest, "BAD_REQUEST", "Invalid JSON request body")
		return
	}
	// Always stamp the authenticated caller; ignore any client-supplied user_id.
	req.UserID = userID

	hold, err := h.service.CreateHold(req)
	if err != nil {
		// A BookingError is something the buyer can act on and already carries
		// the wording to show them. Collapsing all of these into one generic
		// 409 told a buyer whose seat had just been taken exactly as much as it
		// told one who had hit a per-order cap: nothing.
		var bookingErr *BookingError
		if errors.As(err, &bookingErr) {
			response.Error(w, bookingErr.Status, bookingErr.Code, bookingErr.Message)
			return
		}
		// Anything else is our fault, so it is logged and not shown.
		log.Printf("CreateHold error: %v", err)
		response.Error(w, http.StatusInternalServerError, "INTERNAL_ERROR",
			"We couldn't hold those seats just now. Please try again.")
		return
	}
	response.JSON(w, http.StatusCreated, hold)
}

// handleGetHold lets checkout rebuild the buyer's cart from the hold token,
// with prices read from the database rather than the query string.
func (h *Handler) handleGetHold(w http.ResponseWriter, r *http.Request) {
	userID, ok := authenticatedUserID(r)
	if !ok {
		response.Error(w, http.StatusUnauthorized, "UNAUTHORIZED", "User is not authenticated")
		return
	}

	token := r.PathValue("token")
	if token == "" {
		response.Error(w, http.StatusBadRequest, "BAD_REQUEST", "Hold token is required")
		return
	}

	detail, err := h.service.GetHold(token, userID)
	if err != nil {
		if errors.Is(err, ErrHoldForbidden) {
			response.Error(w, http.StatusForbidden, "FORBIDDEN", "This seat hold belongs to another account.")
			return
		}
		// An expired hold is the ordinary case here, not a fault: the seats are
		// already back on the map by the time this is hit.
		log.Printf("GetHold failed for token: %v", err)
		response.Error(w, http.StatusNotFound, "HOLD_EXPIRED", "This seat hold has expired. Please pick your seats again.")
		return
	}
	response.JSON(w, http.StatusOK, detail)
}

func (h *Handler) handleReleaseHold(w http.ResponseWriter, r *http.Request) {
	userID, ok := authenticatedUserID(r)
	if !ok {
		response.Error(w, http.StatusUnauthorized, "UNAUTHORIZED", "User is not authenticated")
		return
	}

	token := r.PathValue("token")
	if token == "" {
		response.Error(w, http.StatusBadRequest, "BAD_REQUEST", "Hold token is required")
		return
	}

	if err := h.service.ReleaseHold(token, userID); err != nil {
		if errors.Is(err, ErrHoldForbidden) {
			response.Error(w, http.StatusForbidden, "FORBIDDEN", "You cannot release another user's hold.")
			return
		}
		log.Printf("Failed to release hold: %v", err)
		response.Error(w, http.StatusNotFound, "NOT_FOUND", "Failed to release ticket hold")
		return
	}
	response.JSON(w, http.StatusOK, map[string]string{"message": "Hold released"})
}
