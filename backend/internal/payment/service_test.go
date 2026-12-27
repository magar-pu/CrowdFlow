package payment

import (
	"context"
	"crypto/sha512"
	"encoding/hex"
	"errors"
	"math"
	"testing"
	"time"

	"github.com/midtrans/midtrans-go"
	"github.com/midtrans/midtrans-go/coreapi"
	"github.com/midtrans/midtrans-go/snap"
)

func TestGetPaymentConfig_MatchesServerEnvironment(t *testing.T) {
	tests := []struct {
		name          string
		serverKey     string
		clientKey     string
		midtransEnv   string
		wantEnv       string
		wantSnapURL   string
		wantClientKey string
	}{
		{
			name:          "sandbox server key with matching sandbox client key",
			serverKey:     "SB-Mid-server-abc123",
			clientKey:     "SB-Mid-client-xyz789",
			wantEnv:       "sandbox",
			wantSnapURL:   midtransSandboxSnapJS,
			wantClientKey: "SB-Mid-client-xyz789",
		},
		{
			name:          "sandbox server key drops mismatched production client key",
			serverKey:     "SB-Mid-server-abc123",
			clientKey:     "Mid-client-prod999",
			wantEnv:       "sandbox",
			wantSnapURL:   midtransSandboxSnapJS,
			wantClientKey: "",
		},
		{
			name:          "production server key with matching production client key",
			serverKey:     "Mid-server-prod123",
			clientKey:     "Mid-client-prod999",
			wantEnv:       "production",
			wantSnapURL:   midtransProductionSnapJS,
			wantClientKey: "Mid-client-prod999",
		},
		{
			name:          "production server key drops mismatched sandbox client key",
			serverKey:     "Mid-server-prod123",
			clientKey:     "SB-Mid-client-xyz789",
			wantEnv:       "production",
			wantSnapURL:   midtransProductionSnapJS,
			wantClientKey: "",
		},
		{
			name:          "explicit MIDTRANS_ENV=sandbox overrides non-SB server key",
			serverKey:     "Mid-server-custom",
			clientKey:     "SB-Mid-client-xyz789",
			midtransEnv:   "sandbox",
			wantEnv:       "sandbox",
			wantSnapURL:   midtransSandboxSnapJS,
			wantClientKey: "SB-Mid-client-xyz789",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("MIDTRANS_SERVER_KEY", tc.serverKey)
			t.Setenv("MIDTRANS_CLIENT_KEY", tc.clientKey)
			t.Setenv("MIDTRANS_ENV", tc.midtransEnv)

			svc := NewPaymentService(nil, nil)
			cfg := svc.GetPaymentConfig()

			if cfg.Environment != tc.wantEnv {
				t.Errorf("Environment = %q, want %q", cfg.Environment, tc.wantEnv)
			}
			if cfg.SnapURL != tc.wantSnapURL {
				t.Errorf("SnapURL = %q, want %q", cfg.SnapURL, tc.wantSnapURL)
			}
			if cfg.ClientKey != tc.wantClientKey {
				t.Errorf("ClientKey = %q, want %q", cfg.ClientKey, tc.wantClientKey)
			}
		})
	}
}

func TestCalculatePricing_SatisfiesNetAmountInvariant(t *testing.T) {
	methods := []string{"bca_va", "bni_va", "bri_va", "mandiri_bill", "permata_va", "credit_card", "gopay", "shopeepay", "qris", ""}
	for _, pm := range methods {
		for _, passed := range []bool{false, true} {
			p := CalculatePricing(350000, pm, 10.0, passed)
			expectedNet := p.GrossAmount - p.PlatformFee - p.PlatformFeePPN - p.GatewayFee - p.GatewayFeePPN
			if p.NetAmount != expectedNet {
				t.Errorf("pm=%s passed=%v: net_amount=%.2f violates chk_net_amount (want %.2f)", pm, passed, p.NetAmount, expectedNet)
			}
			expectedPPN := math.Round((p.PlatformFee + p.GatewayFee) * 0.11)
			if p.PlatformFeePPN+p.GatewayFeePPN != expectedPPN {
				t.Errorf("pm=%s: total PPN %.0f != %.0f", pm, p.PlatformFeePPN+p.GatewayFeePPN, expectedPPN)
			}
			if passed && p.NetAmount != p.FaceValueTotal+p.EntertainmentTaxAmount {
				t.Errorf("pm=%s passed=true: net %.0f != face+entTax %.0f", pm, p.NetAmount, p.FaceValueTotal+p.EntertainmentTaxAmount)
			}
			if !passed && p.NetAmount != p.FaceValueTotal {
				t.Errorf("pm=%s passed=false: net %.0f != face %.0f", pm, p.NetAmount, p.FaceValueTotal)
			}
		}
	}
}

func TestVerifyMidtransSignature(t *testing.T) {
	serverKey := "SB-Mid-server-secret"
	orderID := "11111111-2222-3333-4444-555555555555"
	statusCode := "200"
	gross := "160980.00"
	sum := sha512.Sum512([]byte(orderID + statusCode + gross + serverKey))
	validSig := hex.EncodeToString(sum[:])

	if !VerifyMidtransSignature(orderID, statusCode, gross, validSig, serverKey) {
		t.Fatal("expected valid signature to pass")
	}
	if VerifyMidtransSignature(orderID, statusCode, "1.00", validSig, serverKey) {
		t.Fatal("expected tampered gross_amount to fail")
	}
	if VerifyMidtransSignature(orderID, statusCode, gross, "deadbeef", serverKey) {
		t.Fatal("expected invalid signature to fail")
	}
	if VerifyMidtransSignature(orderID, statusCode, gross, validSig, "") {
		t.Fatal("expected empty serverKey to fail")
	}
}

// ──────────── Fakes for Service Unit Tests ────────────

type fakeRepo struct {
	holdSnap       *HoldSnapshot
	existingOrder  *Order
	createdOrder   *Order
	createdItems   []OrderItemInput
	ordersByID     map[string]*Order
	statusResp     *OrderStatusResponse
	settleCalls    int
	terminalCalls  int
	lastTerminalSt string
	deleteCalls    int
	mailDetails    *OrderMailDetails
	settleErr      error
	flagCalls      int
}

func (f *fakeRepo) ResolveHoldForCheckout(ctx context.Context, holdToken string, userID int) (*HoldSnapshot, error) {
	if f.holdSnap == nil {
		return nil, ErrHoldExpired
	}
	return f.holdSnap, nil
}
func (f *fakeRepo) FindExistingOrderByHoldToken(ctx context.Context, holdToken string, userID int) (*Order, error) {
	return f.existingOrder, nil
}
func (f *fakeRepo) CreateOrderWithItems(ctx context.Context, order *Order, items []OrderItemInput) error {
	order.ID = "order-uuid-1"
	f.createdOrder = order
	f.createdItems = items
	if f.ordersByID == nil {
		f.ordersByID = map[string]*Order{}
	}
	f.ordersByID[order.ID] = order
	return nil
}
func (f *fakeRepo) UpdateOrderSnapToken(ctx context.Context, orderID, snapToken, redirectURL string) error {
	if o, ok := f.ordersByID[orderID]; ok {
		o.SnapToken = snapToken
		o.SnapRedirectURL = redirectURL
	}
	return nil
}
func (f *fakeRepo) DeletePendingOrder(ctx context.Context, orderID string) error {
	f.deleteCalls++
	return nil
}
func (f *fakeRepo) SettleOrderPaid(ctx context.Context, orderID, externalTransactionID string) (bool, error) {
	f.settleCalls++
	o, ok := f.ordersByID[orderID]
	if !ok {
		return false, ErrOrderNotFound
	}
	if o.Status == "paid" || o.Status == "refund_pending" || o.Status == "refunded" {
		return false, nil
	}
	if f.settleErr != nil {
		return false, f.settleErr
	}
	o.Status = "paid"
	if f.statusResp != nil && f.statusResp.OrderID == orderID {
		f.statusResp.Status = "paid"
		f.statusResp.Tickets = []OrderTicketDTO{{ID: "tkt-1", OrderID: orderID, TicketStatus: "issued"}}
	}
	return true, nil
}
func (f *fakeRepo) MarkOrderRefundPending(ctx context.Context, orderID, externalTransactionID string) (bool, error) {
	f.flagCalls++
	o, ok := f.ordersByID[orderID]
	if !ok {
		return false, nil
	}
	if o.Status == "pending" || o.Status == "expired" || o.Status == "failed" {
		o.Status = "refund_pending"
		return true, nil
	}
	return false, nil
}
func (f *fakeRepo) MarkOrderTerminal(ctx context.Context, orderID, status, externalTransactionID string) error {
	f.terminalCalls++
	f.lastTerminalSt = status
	if o, ok := f.ordersByID[orderID]; ok && o.Status == "pending" {
		o.Status = status
	}
	return nil
}
func (f *fakeRepo) MarkOrderRefunded(ctx context.Context, orderID, externalTransactionID string) error {
	if o, ok := f.ordersByID[orderID]; ok && (o.Status == "paid" || o.Status == "refund_pending") {
		o.Status = "refunded"
	}
	return nil
}
func (f *fakeRepo) GetOrderByID(ctx context.Context, orderID string) (*Order, error) {
	if o, ok := f.ordersByID[orderID]; ok {
		return o, nil
	}
	return nil, ErrOrderNotFound
}
func (f *fakeRepo) GetOrderStatusWithTickets(ctx context.Context, orderID string, userID int) (*OrderStatusResponse, error) {
	if f.statusResp == nil || f.statusResp.OrderID != orderID {
		return nil, ErrOrderNotFound
	}
	cp := *f.statusResp
	return &cp, nil
}
func (f *fakeRepo) GetOrderDetailsForMail(ctx context.Context, orderID string) (*OrderMailDetails, error) {
	if f.mailDetails != nil {
		return f.mailDetails, nil
	}
	return &OrderMailDetails{
		PurchaserEmail: "buyer@example.com",
		EventTitle:     "Test Event",
		DateVenue:      "24 Dec 2026 • Main Hall",
		TicketTier:     "VIP",
		TicketCode:     orderID,
	}, nil
}
func (f *fakeRepo) GetUserForPayment(ctx context.Context, userID int) (string, string, error) {
	return "buyer@example.com", "Test Buyer", nil
}

type fakeSnap struct {
	lastReq *snap.Request
	resp    *snap.Response
	err     *midtrans.Error
}

func (f *fakeSnap) CreateTransaction(req *snap.Request) (*snap.Response, *midtrans.Error) {
	f.lastReq = req
	if f.err != nil {
		return nil, f.err
	}
	return f.resp, nil
}

type fakeCoreAPI struct {
	calls int
	resp  *coreapi.TransactionStatusResponse
	err   *midtrans.Error
}

func (f *fakeCoreAPI) CheckTransaction(orderID string) (*coreapi.TransactionStatusResponse, *midtrans.Error) {
	f.calls++
	if f.err != nil {
		return nil, f.err
	}
	return f.resp, nil
}

func TestCreateMidtransTransaction_DerivesServerPriceAndBalancedItems(t *testing.T) {
	t.Setenv("MIDTRANS_SERVER_KEY", "SB-Mid-server-test")
	repo := &fakeRepo{
		holdSnap: &HoldSnapshot{
			HoldToken:                   "hold-abc",
			UserID:                      42,
			EventID:                     8,
			EventTitle:                  "Concert",
			EntertainmentTaxRate:        10,
			EntertainmentTaxPassedBuyer: true,
			TTL:                         8 * time.Minute,
			Items: []OrderItemInput{
				{TicketTierID: 1, TierName: "VIP", UnitPrice: 200000, Quantity: 2, SeatMatrixIDs: []int{101, 102}},
			},
		},
	}
	fs := &fakeSnap{resp: &snap.Response{Token: "snap-tok-1", RedirectURL: "https://app.sandbox.midtrans.com/snap/v4/redirection/snap-tok-1"}}

	svc := NewPaymentService(repo, nil)
	svc.snapAPI = fs

	// Client attempts to tamper UnitFaceValue to Rp 1 — must be completely ignored!
	resp, err := svc.CreateMidtransTransaction(context.Background(), 42, &CreateOrderRequest{
		HoldToken:     "hold-abc",
		EventID:       8,
		PaymentMethod: "bca_va",
		CartItems: []CartItem{
			{TicketCategoryID: "1", UnitFaceValue: 1, Quantity: 1},
		},
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if resp.SnapToken != "snap-tok-1" {
		t.Fatalf("got snap token %q, want snap-tok-1", resp.SnapToken)
	}
	if repo.createdOrder.TicketFaceValueTotal != 400000 {
		t.Fatalf("face value = %.0f, want 400000 (client tamper ignored)", repo.createdOrder.TicketFaceValueTotal)
	}
	if repo.createdOrder.Quantity != 2 {
		t.Fatalf("quantity = %d, want 2", repo.createdOrder.Quantity)
	}
	// Verify Midtrans ItemDetails sum == GrossAmt exactly
	var itemSum int64
	for _, it := range *fs.lastReq.Items {
		itemSum += it.Price * int64(it.Qty)
	}
	if itemSum != fs.lastReq.TransactionDetails.GrossAmt {
		t.Fatalf("Midtrans items sum (%d) != GrossAmt (%d)", itemSum, fs.lastReq.TransactionDetails.GrossAmt)
	}
	if fs.lastReq.Expiry == nil || fs.lastReq.Expiry.Unit != "minute" || fs.lastReq.Expiry.Duration != 8 {
		t.Fatalf("unexpected expiry: %+v", fs.lastReq.Expiry)
	}
}

func TestHandleMidtransWebhook_SignatureAndIdempotency(t *testing.T) {
	serverKey := "SB-Mid-server-test"
	t.Setenv("MIDTRANS_SERVER_KEY", serverKey)

	orderID := "ord-123"
	grossStr := "160980.00"
	statusCode := "200"
	sum := sha512.Sum512([]byte(orderID + statusCode + grossStr + serverKey))
	sig := hex.EncodeToString(sum[:])

	repo := &fakeRepo{
		ordersByID: map[string]*Order{
			orderID: {ID: orderID, GrossAmount: 160980, Status: "pending"},
		},
	}
	svc := NewPaymentService(repo, nil)

	// 1. Tampered signature must fail with ErrInvalidSignature
	err := svc.HandleMidtransWebhook(context.Background(), map[string]interface{}{
		"order_id":           orderID,
		"status_code":        statusCode,
		"gross_amount":       grossStr,
		"signature_key":      "bad-signature",
		"transaction_status": "settlement",
	})
	if !errors.Is(err, ErrInvalidSignature) {
		t.Fatalf("want ErrInvalidSignature, got %v", err)
	}

	// 2. Valid webhook settles order
	err = svc.HandleMidtransWebhook(context.Background(), map[string]interface{}{
		"order_id":           orderID,
		"status_code":        statusCode,
		"gross_amount":       grossStr,
		"signature_key":      sig,
		"transaction_status": "settlement",
		"transaction_id":     "tx-1",
	})
	if err != nil {
		t.Fatalf("valid webhook failed: %v", err)
	}
	if repo.ordersByID[orderID].Status != "paid" {
		t.Fatalf("order status = %s, want paid", repo.ordersByID[orderID].Status)
	}

	// 3. Delayed expire webhook must NOT revert paid order
	err = svc.HandleMidtransWebhook(context.Background(), map[string]interface{}{
		"order_id":           orderID,
		"status_code":        statusCode,
		"gross_amount":       grossStr,
		"signature_key":      sig,
		"transaction_status": "expire",
	})
	if err != nil {
		t.Fatalf("delayed expire webhook error: %v", err)
	}
	if repo.ordersByID[orderID].Status != "paid" {
		t.Fatalf("paid order was overwritten to %s", repo.ordersByID[orderID].Status)
	}

	// 4. Refund webhook transitions paid -> refunded
	err = svc.HandleMidtransWebhook(context.Background(), map[string]interface{}{
		"order_id":           orderID,
		"status_code":        statusCode,
		"gross_amount":       grossStr,
		"signature_key":      sig,
		"transaction_status": "refund",
		"transaction_id":     "tx-1",
	})
	if err != nil {
		t.Fatalf("refund webhook error: %v", err)
	}
	if repo.ordersByID[orderID].Status != "refunded" {
		t.Fatalf("order status = %s, want refunded", repo.ordersByID[orderID].Status)
	}
}

func TestGetOrderStatus_ReconcilesWithMidtransAndThrottles(t *testing.T) {
	t.Setenv("MIDTRANS_SERVER_KEY", "SB-Mid-server-test")
	orderID := "ord-poll-1"

	repo := &fakeRepo{
		ordersByID: map[string]*Order{
			orderID: {ID: orderID, GrossAmount: 100000, Status: "pending"},
		},
		statusResp: &OrderStatusResponse{
			OrderID:     orderID,
			Status:      "pending",
			GrossAmount: 100000,
			Tickets:     []OrderTicketDTO{},
		},
	}
	fc := &fakeCoreAPI{
		resp: &coreapi.TransactionStatusResponse{
			OrderID:           orderID,
			GrossAmount:       "100000.00",
			TransactionStatus: "pending",
		},
	}

	svc := NewPaymentService(repo, nil)
	svc.coreAPI = fc

	// First poll hits Midtrans Core API
	res, err := svc.GetOrderStatus(context.Background(), orderID, 1)
	if err != nil || res.Status != "pending" {
		t.Fatalf("first poll unexpected: res=%+v err=%v", res, err)
	}
	if fc.calls != 1 {
		t.Fatalf("expected 1 CheckTransaction call, got %d", fc.calls)
	}

	// Immediate second poll within 3s is throttled (no extra Midtrans API hit)
	_, err = svc.GetOrderStatus(context.Background(), orderID, 1)
	if err != nil {
		t.Fatalf("second poll error: %v", err)
	}
	if fc.calls != 1 {
		t.Fatalf("expected throttle to keep CheckTransaction at 1, got %d", fc.calls)
	}

	// Simulate throttle elapsed and Midtrans reports settlement -> settles & returns tickets
	svc.lastReconcile[orderID] = time.Now().Add(-5 * time.Second)
	fc.resp = &coreapi.TransactionStatusResponse{
		OrderID:           orderID,
		GrossAmount:       "100000.00",
		TransactionStatus: "settlement",
		TransactionID:     "tx-settled",
	}

	res, err = svc.GetOrderStatus(context.Background(), orderID, 1)
	if err != nil {
		t.Fatalf("reconcile poll error: %v", err)
	}
	if res.Status != "paid" || len(res.Tickets) != 1 {
		t.Fatalf("expected settled paid order with 1 ticket, got status=%s tickets=%d", res.Status, len(res.Tickets))
	}
}

func TestHandleMidtransWebhook_UnfulfillablePaymentFlagsRefundPending(t *testing.T) {
	serverKey := "SB-Mid-server-test"
	t.Setenv("MIDTRANS_SERVER_KEY", serverKey)

	orderID := "ord-late-1"
	grossStr := "160980.00"
	statusCode := "200"
	sum := sha512.Sum512([]byte(orderID + statusCode + grossStr + serverKey))
	sig := hex.EncodeToString(sum[:])
	webhook := func(txStatus string) map[string]interface{} {
		return map[string]interface{}{
			"order_id":           orderID,
			"status_code":        statusCode,
			"gross_amount":       grossStr,
			"signature_key":      sig,
			"transaction_status": txStatus,
			"transaction_id":     "tx-late",
		}
	}

	otherErr := errors.New("db connection reset")
	tests := []struct {
		name       string
		settleErr  error
		wantErr    error
		wantStatus string
	}{
		{"seats gone", ErrSeatsNoLongerAvail, nil, "refund_pending"},
		{"quota gone", ErrInsufficientQuota, nil, "refund_pending"},
		{"other error is returned, not flagged", otherErr, otherErr, "pending"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			repo := &fakeRepo{
				ordersByID: map[string]*Order{orderID: {ID: orderID, GrossAmount: 160980, Status: "pending"}},
				settleErr:  tc.settleErr,
			}
			svc := NewPaymentService(repo, nil)

			err := svc.HandleMidtransWebhook(context.Background(), webhook("settlement"))
			if !errors.Is(err, tc.wantErr) || (tc.wantErr == nil && err != nil) {
				t.Fatalf("err = %v, want %v", err, tc.wantErr)
			}
			if got := repo.ordersByID[orderID].Status; got != tc.wantStatus {
				t.Fatalf("status = %s, want %s", got, tc.wantStatus)
			}
			if tc.wantStatus == "pending" && repo.flagCalls != 0 {
				t.Fatalf("MarkOrderRefundPending called %d times for an unrelated error", repo.flagCalls)
			}

			if tc.wantStatus == "refund_pending" {
				// Redelivered settlement stays flagged and answers 200.
				if err := svc.HandleMidtransWebhook(context.Background(), webhook("settlement")); err != nil {
					t.Fatalf("redelivered settlement error: %v", err)
				}
				if got := repo.ordersByID[orderID].Status; got != "refund_pending" {
					t.Fatalf("status after redelivery = %s, want refund_pending", got)
				}
				// Midtrans refund webhook moves it to refunded.
				if err := svc.HandleMidtransWebhook(context.Background(), webhook("refund")); err != nil {
					t.Fatalf("refund webhook error: %v", err)
				}
				if got := repo.ordersByID[orderID].Status; got != "refunded" {
					t.Fatalf("status after refund = %s, want refunded", got)
				}
			}
		})
	}
}
