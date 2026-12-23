package ticket

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"crowdflow-backend/internal/middleware"
	"crowdflow-backend/internal/response"
)

type stubRepo struct {
	vaultCalled       bool
	lastVaultTicketID string
	lastVaultUserID   int
	vaultResp         *TicketVaultResponse
	vaultErr          error

	qrCalled       bool
	lastQRTicketID string
	lastQRUserID   int
	qrResp         *TicketQRResponse
	qrErr          error
}

func (s *stubRepo) GetUserTickets(userID int) ([]*Ticket, error) {
	return []*Ticket{}, nil
}

func (s *stubRepo) GetTicketByID(ticketID string, userID int) (*Ticket, error) {
	s.lastQRTicketID = ticketID
	s.lastQRUserID = userID
	return &Ticket{ID: ticketID}, s.qrErr
}

func (s *stubRepo) GetOrCreateDynamicToken(ticketID string) (*TicketQRResponse, error) {
	s.qrCalled = true
	if s.qrResp != nil {
		return s.qrResp, s.qrErr
	}
	return &TicketQRResponse{TicketID: ticketID, SecureToken: "tok"}, s.qrErr
}

func (s *stubRepo) GetTicketVaultData(ticketID string, userID int) (*TicketVaultResponse, error) {
	s.vaultCalled = true
	s.lastVaultTicketID = ticketID
	s.lastVaultUserID = userID
	if s.vaultResp != nil {
		return s.vaultResp, s.vaultErr
	}
	return &TicketVaultResponse{
		TicketID:            ticketID,
		OrderID:             "ord-1",
		EventID:             7,
		EventName:           "Test Event",
		TierName:            "VIP",
		TicketStatus:        "issued",
		SecretKey:           "JBSWY3DPEHPK3PXPJBSWY3DPEHPK3PXP",
		TOTPIntervalSeconds: 30,
	}, s.vaultErr
}

func requireClaimsMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, ok := middleware.GetClaims(r.Context()); !ok {
			response.Error(w, http.StatusUnauthorized, "UNAUTHORIZED", "Missing auth")
			return
		}
		next.ServeHTTP(w, r)
	})
}

func withClaims(r *http.Request, userID string) *http.Request {
	claims := &middleware.UserClaims{
		UserID: userID,
		Email:  "holder@example.com",
		Roles:  []string{"user"},
	}
	return r.WithContext(context.WithValue(r.Context(), middleware.UserContextKey, claims))
}

func TestGetTicketVault_AuthAndUserID(t *testing.T) {
	repo := &stubRepo{}
	svc := NewService(repo, nil)
	h := NewHandler(svc)

	mux := http.NewServeMux()
	h.RegisterRoutes(mux, requireClaimsMiddleware)

	// 1. Missing auth -> 401 and repo never called
	req := httptest.NewRequest(http.MethodGet, "/tickets/tkt-123/vault", nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for unauthenticated vault request, got %d", rec.Code)
	}
	if repo.vaultCalled {
		t.Fatalf("expected repo not to be called when unauthenticated")
	}

	// 2. Handler directly without claims -> 401 (defense in depth)
	rawMux := http.NewServeMux()
	h.RegisterRoutes(rawMux, func(next http.Handler) http.Handler { return next })
	for _, tc := range []struct {
		name string
		req  *http.Request
	}{
		{"missing claims", httptest.NewRequest(http.MethodGet, "/tickets/tkt-123/vault", nil)},
		{"zero userID", withClaims(httptest.NewRequest(http.MethodGet, "/tickets/tkt-123/vault", nil), "0")},
		{"non-numeric userID", withClaims(httptest.NewRequest(http.MethodGet, "/tickets/tkt-123/vault", nil), "abc")},
		{"negative userID", withClaims(httptest.NewRequest(http.MethodGet, "/tickets/tkt-123/vault", nil), "-5")},
	} {
		repo.vaultCalled = false
		w := httptest.NewRecorder()
		rawMux.ServeHTTP(w, tc.req)
		if w.Code != http.StatusUnauthorized {
			t.Fatalf("%s: expected 401, got %d", tc.name, w.Code)
		}
		if repo.vaultCalled {
			t.Fatalf("%s: expected repo not to be called", tc.name)
		}
	}

	// 3. Valid claims -> 200 and exact userID forwarded
	req = withClaims(httptest.NewRequest(http.MethodGet, "/tickets/tkt-456/vault", nil), "42")
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 for authorized vault request, got %d (body: %s)", rec.Code, rec.Body.String())
	}
	if !repo.vaultCalled || repo.lastVaultUserID != 42 || repo.lastVaultTicketID != "tkt-456" {
		t.Fatalf("expected repo called with (tkt-456, 42), got called=%v (%q, %d)",
			repo.vaultCalled, repo.lastVaultTicketID, repo.lastVaultUserID)
	}

	var envelope struct {
		Data TicketVaultResponse `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &envelope); err != nil {
		t.Fatalf("failed to decode vault response: %v", err)
	}
	if envelope.Data.TOTPIntervalSeconds != 30 {
		t.Fatalf("expected totpIntervalSeconds=30, got %d", envelope.Data.TOTPIntervalSeconds)
	}
}

func TestGetTicketQR_RequiresAuth(t *testing.T) {
	repo := &stubRepo{}
	svc := NewService(repo, nil)
	h := NewHandler(svc)

	mux := http.NewServeMux()
	h.RegisterRoutes(mux, requireClaimsMiddleware)

	req := httptest.NewRequest(http.MethodGet, "/tickets/tkt-123/qr", nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for unauthenticated qr request, got %d", rec.Code)
	}
	if repo.qrCalled {
		t.Fatalf("expected repo not to be called when unauthenticated")
	}

	req = withClaims(httptest.NewRequest(http.MethodGet, "/tickets/tkt-123/qr", nil), "77")
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 for authorized qr request, got %d", rec.Code)
	}
	if repo.lastQRUserID != 77 || repo.lastQRTicketID != "tkt-123" {
		t.Fatalf("expected repo called with (tkt-123, 77), got (%q, %d)", repo.lastQRTicketID, repo.lastQRUserID)
	}
}

func TestRemovedInsecureEndpoints(t *testing.T) {
	repo := &stubRepo{}
	svc := NewService(repo, nil)
	h := NewHandler(svc)

	mux := http.NewServeMux()
	h.RegisterRoutes(mux, func(next http.Handler) http.Handler { return next })

	endpoints := []struct {
		method string
		path   string
	}{
		{http.MethodPost, "/orders/complete-payment"},
		{http.MethodPost, "/tickets/tkt-123/request-otp"},
		{http.MethodPost, "/tickets/tkt-123/verify-otp"},
	}

	for _, ep := range endpoints {
		req := withClaims(httptest.NewRequest(ep.method, ep.path, nil), "42")
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusNotFound && rec.Code != http.StatusMethodNotAllowed {
			t.Fatalf("%s %s: expected 404 or 405, got %d", ep.method, ep.path, rec.Code)
		}
	}
}

func TestGenerateBase32Secret(t *testing.T) {
	const base32Alphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZ234567"
	seen := make(map[string]struct{}, 32)

	for i := 0; i < 32; i++ {
		secret, err := generateBase32Secret()
		if err != nil {
			t.Fatalf("unexpected error generating secret: %v", err)
		}
		if len(secret) != 32 {
			t.Fatalf("expected 32-char secret, got len=%d (%q)", len(secret), secret)
		}
		for _, r := range secret {
			if !strings.ContainsRune(base32Alphabet, r) {
				t.Fatalf("invalid RFC 4648 base32 char %q in secret %q", r, secret)
			}
		}
		if _, exists := seen[secret]; exists {
			t.Fatalf("duplicate secret generated: %q", secret)
		}
		seen[secret] = struct{}{}
	}
}
