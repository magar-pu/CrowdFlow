package payment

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

func (h *Handler) RegisterRoutes(mux *http.ServeMux, authMiddleware func(http.Handler) http.Handler) {
	mux.HandleFunc("GET /payment/config", h.getConfig)
	mux.Handle("POST /orders", authMiddleware(http.HandlerFunc(h.createOrder)))
	mux.Handle("GET /orders/{orderId}", authMiddleware(http.HandlerFunc(h.getOrderStatus)))

	// Webhook is public so Midtrans can reach it; authenticated via SHA-512 signature_key
	mux.HandleFunc("POST /payment/webhook", h.handleWebhook)
}

func (h *Handler) getConfig(w http.ResponseWriter, r *http.Request) {
	response.JSON(w, http.StatusOK, h.service.GetPaymentConfig())
}

func (h *Handler) createOrder(w http.ResponseWriter, r *http.Request) {
	claims, ok := middleware.GetClaims(r.Context())
	if !ok {
		response.Error(w, http.StatusUnauthorized, "UNAUTHORIZED", "User is not authenticated")
		return
	}

	userID, err := strconv.Atoi(claims.UserID)
	if err != nil || userID <= 0 {
		response.Error(w, http.StatusUnauthorized, "UNAUTHORIZED", "Invalid user identifier in token claims")
		return
	}

	var req CreateOrderRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		response.Error(w, http.StatusBadRequest, "INVALID_INPUT", "Invalid JSON body")
		return
	}

	resp, err := h.service.CreateMidtransTransaction(r.Context(), userID, &req)
	if err != nil {
		log.Printf("Order creation failed for user %d: %v", userID, err)
		switch {
		case errors.Is(err, ErrInvalidRequest):
			response.Error(w, http.StatusBadRequest, "INVALID_INPUT", err.Error())
		case errors.Is(err, ErrHoldExpired):
			response.Error(w, http.StatusGone, "HOLD_EXPIRED", "Your seat hold has expired. Please pick your seats again.")
		case errors.Is(err, ErrHoldForbidden):
			response.Error(w, http.StatusForbidden, "FORBIDDEN", "This seat hold belongs to another account.")
		case errors.Is(err, ErrSeatsNoLongerAvail):
			response.Error(w, http.StatusConflict, "SEATS_UNAVAILABLE", "One or more selected seats are no longer available.")
		case errors.Is(err, ErrInsufficientQuota):
			response.Error(w, http.StatusConflict, "INSUFFICIENT_QUOTA", "Not enough tickets remain in this category.")
		case errors.Is(err, ErrOrderConflict):
			response.Error(w, http.StatusConflict, "ORDER_CONFLICT", err.Error())
		default:
			response.Error(w, http.StatusInternalServerError, "INTERNAL_ERROR", "Failed to process payment transaction")
		}
		return
	}

	response.JSON(w, http.StatusOK, resp)
}

func (h *Handler) getOrderStatus(w http.ResponseWriter, r *http.Request) {
	claims, ok := middleware.GetClaims(r.Context())
	if !ok {
		response.Error(w, http.StatusUnauthorized, "UNAUTHORIZED", "User is not authenticated")
		return
	}

	userID, err := strconv.Atoi(claims.UserID)
	if err != nil || userID <= 0 {
		response.Error(w, http.StatusUnauthorized, "UNAUTHORIZED", "Invalid user identifier in token claims")
		return
	}

	orderID := r.PathValue("orderId")
	if orderID == "" {
		response.Error(w, http.StatusBadRequest, "INVALID_INPUT", "Order ID is required")
		return
	}

	resp, err := h.service.GetOrderStatus(r.Context(), orderID, userID)
	if err != nil {
		if errors.Is(err, ErrOrderNotFound) {
			response.Error(w, http.StatusNotFound, "NOT_FOUND", "Order not found")
			return
		}
		log.Printf("GetOrderStatus failed for user %d order %s: %v", userID, orderID, err)
		response.Error(w, http.StatusInternalServerError, "INTERNAL_ERROR", "Failed to load order status")
		return
	}

	response.JSON(w, http.StatusOK, resp)
}

func (h *Handler) handleWebhook(w http.ResponseWriter, r *http.Request) {
	var payload map[string]interface{}
	if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
		response.Error(w, http.StatusBadRequest, "INVALID_INPUT", "Invalid JSON payload")
		return
	}

	if err := h.service.HandleMidtransWebhook(r.Context(), payload); err != nil {
		log.Printf("Webhook handling failed: %v", err)
		switch {
		case errors.Is(err, ErrInvalidSignature):
			response.Error(w, http.StatusForbidden, "INVALID_SIGNATURE", "Invalid webhook signature")
		case errors.Is(err, ErrInvalidRequest), errors.Is(err, ErrAmountMismatch):
			response.Error(w, http.StatusBadRequest, "INVALID_WEBHOOK", err.Error())
		case errors.Is(err, ErrOrderNotFound):
			response.Error(w, http.StatusNotFound, "NOT_FOUND", "Order not found")
		default:
			response.Error(w, http.StatusInternalServerError, "WEBHOOK_FAILED", "Failed to process webhook")
		}
		return
	}

	response.JSON(w, http.StatusOK, map[string]string{"status": "ok"})
}
