package payment

import (
	"context"
	"crypto/sha512"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"math"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"crowdflow-backend/internal/mail"

	"github.com/midtrans/midtrans-go"
	"github.com/midtrans/midtrans-go/coreapi"
	"github.com/midtrans/midtrans-go/snap"
)

type snapCreator interface {
	CreateTransaction(req *snap.Request) (*snap.Response, *midtrans.Error)
}

type txStatusChecker interface {
	CheckTransaction(orderID string) (*coreapi.TransactionStatusResponse, *midtrans.Error)
}

type PaymentService struct {
	repo          Repository
	snapClient    snap.Client
	snapAPI       snapCreator
	coreAPI       txStatusChecker
	serverKey     string
	clientKey     string
	frontendURL   string
	mailService   mail.Service
	reconcileMu   sync.Mutex
	lastReconcile map[string]time.Time
}

const (
	midtransSandboxSnapJS    = "https://app.sandbox.midtrans.com/snap/snap.js"
	midtransProductionSnapJS = "https://app.midtrans.com/snap/snap.js"

	primaryPlatformFeeRate = 4.00 // 4%
	ppnRate                = 11.00 // 11% applied to platform_fee + gateway_fee
	reconcileMinInterval   = 3 * time.Second
)

func midtransEnvironment(serverKey string) midtrans.EnvironmentType {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("MIDTRANS_ENV"))) {
	case "production":
		return midtrans.Production
	case "sandbox":
		return midtrans.Sandbox
	}
	if strings.HasPrefix(serverKey, "SB-") {
		return midtrans.Sandbox
	}
	return midtrans.Production
}

func midtransEnvName(env midtrans.EnvironmentType) string {
	if env == midtrans.Production {
		return "production"
	}
	return "sandbox"
}

func NewPaymentService(repo Repository, mailService mail.Service) *PaymentService {
	serverKey := strings.TrimSpace(os.Getenv("MIDTRANS_SERVER_KEY"))
	clientKey := strings.TrimSpace(os.Getenv("MIDTRANS_CLIENT_KEY"))
	frontendURL := strings.TrimRight(strings.TrimSpace(os.Getenv("FRONTEND_URL")), "/")
	if frontendURL == "" {
		frontendURL = "http://localhost"
	}
	env := midtransEnvironment(serverKey)

	switch {
	case serverKey == "":
		log.Printf("[WARN] payment: MIDTRANS_SERVER_KEY is empty — every transaction will fail with 401")
	case env == midtrans.Production:
		log.Printf("[WARN] payment: Midtrans PRODUCTION environment — transactions are real")
	default:
		log.Printf("payment: Midtrans sandbox environment")
	}

	if clientKey != "" && !clientKeyMatchesEnv(clientKey, env) {
		log.Printf("[WARN] payment: MIDTRANS_CLIENT_KEY prefix does not match %s environment; ignoring mismatched client key", midtransEnvName(env))
		clientKey = ""
	}

	var s snap.Client
	s.New(serverKey, env)

	var c coreapi.Client
	c.New(serverKey, env)

	return &PaymentService{
		repo:          repo,
		snapClient:    s,
		snapAPI:       &s,
		coreAPI:       &c,
		serverKey:     serverKey,
		clientKey:     clientKey,
		frontendURL:   frontendURL,
		mailService:   mailService,
		lastReconcile: make(map[string]time.Time),
	}
}

func clientKeyMatchesEnv(clientKey string, env midtrans.EnvironmentType) bool {
	isSandboxKey := strings.HasPrefix(clientKey, "SB-")
	if env == midtrans.Sandbox {
		return isSandboxKey
	}
	return !isSandboxKey
}

func (s *PaymentService) GetPaymentConfig() PaymentConfigResponse {
	snapURL := midtransSandboxSnapJS
	if s.snapClient.Env == midtrans.Production {
		snapURL = midtransProductionSnapJS
	}
	return PaymentConfigResponse{
		Environment: midtransEnvName(s.snapClient.Env),
		SnapURL:     snapURL,
		ClientKey:   s.clientKey,
	}
}

// CalculatePricing computes the authoritative whole-Rupiah fee/tax breakdown
// matching frontend/src/lib/pricing.ts and PostgreSQL's chk_net_amount
// constraint: net_amount = gross_amount - platform_fee - platform_fee_ppn - gateway_fee - gateway_fee_ppn.
func CalculatePricing(faceValueTotal float64, paymentMethod string, entTaxRate float64, entTaxPassedToBuyer bool) PricingBreakdown {
	face := math.Round(faceValueTotal)
	platformFee := math.Round(face * (primaryPlatformFeeRate / 100.0))

	var gatewayFee float64
	switch paymentMethod {
	case "credit_card":
		gatewayFee = math.Round((face + platformFee) * 0.029)
	case "gopay", "shopeepay":
		gatewayFee = math.Round((face + platformFee) * 0.02)
	case "qris":
		gatewayFee = math.Round((face + platformFee) * 0.007)
	case "bca_va", "bni_va", "bri_va", "mandiri_bill", "permata_va":
		gatewayFee = 4000
	default:
		gatewayFee = 0
	}

	// Keep total PPN identical to frontend round((platformFee + gatewayFee) * 0.11)
	// while splitting cleanly into platform_fee_ppn + gateway_fee_ppn for orders.
	totalPPN := math.Round((platformFee + gatewayFee) * (ppnRate / 100.0))
	platformFeePPN := math.Round(platformFee * (ppnRate / 100.0))
	gatewayFeePPN := totalPPN - platformFeePPN
	if gatewayFeePPN < 0 {
		gatewayFeePPN = 0
		platformFeePPN = totalPPN
	}

	entTaxAmount := 0.0
	if entTaxRate > 0 {
		entTaxAmount = math.Round(face * (entTaxRate / 100.0))
	}

	gross := face + platformFee + platformFeePPN + gatewayFee + gatewayFeePPN
	if entTaxPassedToBuyer {
		gross += entTaxAmount
	}
	net := gross - platformFee - platformFeePPN - gatewayFee - gatewayFeePPN

	return PricingBreakdown{
		FaceValueTotal:              face,
		PlatformFeeRate:             primaryPlatformFeeRate,
		PlatformFee:                 platformFee,
		PlatformFeePPN:              platformFeePPN,
		GatewayFee:                  gatewayFee,
		GatewayFeePPN:               gatewayFeePPN,
		PPNRate:                     ppnRate,
		EntertainmentTaxRate:        entTaxRate,
		EntertainmentTaxAmount:      entTaxAmount,
		EntertainmentTaxPassedBuyer: entTaxPassedToBuyer,
		GrossAmount:                 gross,
		NetAmount:                   net,
	}
}

// VerifyMidtransSignature checks SHA512(order_id + status_code + gross_amount + serverKey)
// in constant time.
func VerifyMidtransSignature(orderID, statusCode, grossAmount, signatureKey, serverKey string) bool {
	if orderID == "" || statusCode == "" || grossAmount == "" || signatureKey == "" || serverKey == "" {
		return false
	}
	sum := sha512.Sum512([]byte(orderID + statusCode + grossAmount + serverKey))
	expected := hex.EncodeToString(sum[:])
	provided := strings.ToLower(strings.TrimSpace(signatureKey))
	return subtle.ConstantTimeCompare([]byte(expected), []byte(provided)) == 1
}

func mapDBPaymentMethod(pm string) string {
	switch pm {
	case "bca_va", "bni_va", "bri_va", "mandiri_bill", "permata_va", "bank_transfer":
		return "bank_transfer"
	case "qris":
		return "qris"
	case "gopay":
		return "gopay"
	case "shopeepay":
		return "shopeepay"
	case "credit_card":
		return "credit_card"
	case "debit_card":
		return "debit_card"
	default:
		return "snap"
	}
}

func mapSnapPaymentTypes(pm string) []snap.SnapPaymentType {
	switch pm {
	case "bca_va":
		return []snap.SnapPaymentType{snap.PaymentTypeBCAVA}
	case "bni_va":
		return []snap.SnapPaymentType{snap.PaymentTypeBNIVA}
	case "bri_va":
		return []snap.SnapPaymentType{snap.PaymentTypeBRIVA}
	case "permata_va":
		return []snap.SnapPaymentType{snap.PaymentTypePermataVA}
	case "mandiri_bill":
		return []snap.SnapPaymentType{snap.PaymentTypeEChannel}
	case "gopay":
		return []snap.SnapPaymentType{snap.PaymentTypeGopay}
	case "shopeepay":
		return []snap.SnapPaymentType{snap.PaymentTypeShopeepay}
	case "qris":
		return []snap.SnapPaymentType{snap.PaymentTypeGopay, snap.PaymentTypeShopeepay}
	case "credit_card":
		return []snap.SnapPaymentType{snap.PaymentTypeCreditCard}
	default:
		return nil
	}
}

func mapMidtransTransactionStatus(transactionStatus, fraudStatus string) string {
	switch strings.ToLower(strings.TrimSpace(transactionStatus)) {
	case "settlement":
		return "paid"
	case "capture":
		if strings.EqualFold(strings.TrimSpace(fraudStatus), "challenge") {
			return "pending"
		}
		return "paid"
	case "expire":
		return "expired"
	case "cancel", "deny":
		return "failed"
	case "refund", "partial_refund":
		return "refunded"
	default:
		return "pending"
	}
}

func (s *PaymentService) CreateMidtransTransaction(ctx context.Context, userID int, req *CreateOrderRequest) (*CreateOrderResponse, error) {
	holdToken := strings.TrimSpace(req.HoldToken)
	if holdToken == "" {
		return nil, fmt.Errorf("%w: hold_token is required", ErrInvalidRequest)
	}

	// Idempotent retry: handle every existing order state for this hold_token
	// explicitly so double-clicks, payment-method switches, or terminal orders
	// never fall through into a 500 unique-constraint violation.
	if existing, err := s.repo.FindExistingOrderByHoldToken(ctx, holdToken, userID); err != nil {
		return nil, err
	} else if existing != nil {
		switch existing.Status {
		case "pending":
			if existing.SnapToken == "" {
				return nil, fmt.Errorf("%w: order creation is already in progress", ErrOrderConflict)
			}
			requestedType := mapDBPaymentMethod(req.PaymentMethod)
			if req.PaymentMethod != "" && existing.PaymentType != "" && existing.PaymentType != requestedType {
				return nil, fmt.Errorf("%w: payment session already started with a different payment method", ErrOrderConflict)
			}
			return &CreateOrderResponse{
				OrderID:     existing.ID,
				SnapToken:   existing.SnapToken,
				RedirectURL: existing.SnapRedirectURL,
				GrossAmount: existing.GrossAmount,
			}, nil
		case "paid":
			return nil, fmt.Errorf("%w: this seat hold has already been paid", ErrOrderConflict)
		default:
			return nil, ErrHoldExpired
		}
	}

	holdSnap, err := s.repo.ResolveHoldForCheckout(ctx, holdToken, userID)
	if err != nil {
		return nil, err
	}
	if len(holdSnap.Items) == 0 {
		return nil, fmt.Errorf("%w: hold contains no tickets", ErrInvalidRequest)
	}

	var faceValueTotal float64
	totalQty := 0
	for i := range holdSnap.Items {
		holdSnap.Items[i].UnitPrice = math.Round(holdSnap.Items[i].UnitPrice)
		if holdSnap.Items[i].UnitPrice < 0 || holdSnap.Items[i].Quantity <= 0 {
			return nil, fmt.Errorf("%w: invalid tier price or quantity", ErrInvalidRequest)
		}
		faceValueTotal += holdSnap.Items[i].UnitPrice * float64(holdSnap.Items[i].Quantity)
		totalQty += holdSnap.Items[i].Quantity
	}

	pricing := CalculatePricing(
		faceValueTotal,
		req.PaymentMethod,
		holdSnap.EntertainmentTaxRate,
		holdSnap.EntertainmentTaxPassedBuyer,
	)
	if pricing.GrossAmount <= 0 {
		return nil, fmt.Errorf("%w: order total must be positive", ErrInvalidRequest)
	}

	expiryDuration := holdSnap.TTL
	if expiryDuration < time.Minute {
		expiryDuration = time.Minute
	}
	if expiryDuration > 15*time.Minute {
		expiryDuration = 15 * time.Minute
	}
	expiryMins := int64(math.Ceil(expiryDuration.Minutes()))
	if expiryMins < 1 {
		expiryMins = 1
	}

	order := &Order{
		PurchaserID:                 userID,
		EventID:                     holdSnap.EventID,
		OrderType:                   "primary",
		Quantity:                    totalQty,
		TicketFaceValueTotal:        pricing.FaceValueTotal,
		PlatformFeeRate:             pricing.PlatformFeeRate,
		PlatformFee:                 pricing.PlatformFee,
		PlatformFeePPN:              pricing.PlatformFeePPN,
		GatewayFee:                  pricing.GatewayFee,
		GatewayFeePPN:               pricing.GatewayFeePPN,
		PPNRate:                     pricing.PPNRate,
		EntertainmentTaxRate:        pricing.EntertainmentTaxRate,
		EntertainmentTaxAmount:      pricing.EntertainmentTaxAmount,
		EntertainmentTaxPassedBuyer: pricing.EntertainmentTaxPassedBuyer,
		GrossAmount:                 pricing.GrossAmount,
		NetAmount:                   pricing.NetAmount,
		PaymentProvider:             "midtrans",
		PaymentType:                 mapDBPaymentMethod(req.PaymentMethod),
		HoldToken:                   holdToken,
		Status:                      "pending",
		ExpiresAt:                   time.Now().Add(time.Duration(expiryMins) * time.Minute),
	}

	if err := s.repo.CreateOrderWithItems(ctx, order, holdSnap.Items); err != nil {
		return nil, fmt.Errorf("failed to create order: %w", err)
	}

	userEmail, userName, _ := s.repo.GetUserForPayment(ctx, userID)
	if userEmail == "" {
		userEmail = "buyer@crowdflow.com"
	}
	if userName == "" {
		userName = "Ticket Buyer"
	}

	// Build balanced Midtrans ItemDetails so sum(Price * Qty) == int64(order.GrossAmount)
	items := make([]midtrans.ItemDetails, 0, len(holdSnap.Items)+4)
	for _, it := range holdSnap.Items {
		name := it.TierName
		if len(name) > 50 {
			name = name[:50]
		}
		items = append(items, midtrans.ItemDetails{
			ID:    strconv.Itoa(it.TicketTierID),
			Name:  name,
			Price: int64(math.Round(it.UnitPrice)),
			Qty:   int32(it.Quantity),
		})
	}
	if pricing.EntertainmentTaxPassedBuyer && pricing.EntertainmentTaxAmount > 0 {
		items = append(items, midtrans.ItemDetails{
			ID:    "ENT_TAX",
			Name:  "Entertainment Tax",
			Price: int64(pricing.EntertainmentTaxAmount),
			Qty:   1,
		})
	}
	if pricing.PlatformFee > 0 {
		items = append(items, midtrans.ItemDetails{
			ID:    "PLATFORM_FEE",
			Name:  "Platform Service Fee",
			Price: int64(pricing.PlatformFee),
			Qty:   1,
		})
	}
	if pricing.GatewayFee > 0 {
		items = append(items, midtrans.ItemDetails{
			ID:    "GATEWAY_FEE",
			Name:  "Payment Gateway Fee",
			Price: int64(pricing.GatewayFee),
			Qty:   1,
		})
	}
	totalPPN := int64(pricing.PlatformFeePPN + pricing.GatewayFeePPN)
	if totalPPN > 0 {
		items = append(items, midtrans.ItemDetails{
			ID:    "PPN_TAX",
			Name:  "PPN (11%)",
			Price: totalPPN,
			Qty:   1,
		})
	}

	snapReq := &snap.Request{
		TransactionDetails: midtrans.TransactionDetails{
			OrderID:  order.ID,
			GrossAmt: int64(order.GrossAmount),
		},
		CustomerDetail: &midtrans.CustomerDetails{
			FName: userName,
			Email: userEmail,
		},
		Items: &items,
		CreditCard: &snap.CreditCardDetails{
			Secure: true,
		},
		Expiry: &snap.ExpiryDetails{
			Unit:     "minute",
			Duration: expiryMins,
		},
	}

	if enabledPayments := mapSnapPaymentTypes(req.PaymentMethod); len(enabledPayments) > 0 {
		snapReq.EnabledPayments = enabledPayments
	}

	snapResp, midtransErr := s.snapAPI.CreateTransaction(snapReq)
	if midtransErr != nil {
		// Remove orphaned pending order so the buyer can retry cleanly with the same hold.
		_ = s.repo.DeletePendingOrder(ctx, order.ID)
		log.Printf("[ERROR] payment: Midtrans CreateTransaction failed (status %d, endpoint %s): %s",
			midtransErr.StatusCode, s.snapClient.Env.SnapURL(), midtransErr.GetMessage())
		if midtransErr.StatusCode == 401 {
			return nil, fmt.Errorf("midtrans rejected the credentials: MIDTRANS_SERVER_KEY is not valid for the %s environment", midtransEnvName(s.snapClient.Env))
		}
		return nil, fmt.Errorf("midtrans error: %v", midtransErr.GetMessage())
	}

	if err := s.repo.UpdateOrderSnapToken(ctx, order.ID, snapResp.Token, snapResp.RedirectURL); err != nil {
		log.Printf("[WARN] payment: failed to persist snap_token for order %s: %v", order.ID, err)
	}

	return &CreateOrderResponse{
		OrderID:     order.ID,
		SnapToken:   snapResp.Token,
		RedirectURL: snapResp.RedirectURL,
		GrossAmount: order.GrossAmount,
	}, nil
}

func (s *PaymentService) HandleMidtransWebhook(ctx context.Context, payload map[string]interface{}) error {
	orderID, _ := payload["order_id"].(string)
	statusCode, _ := payload["status_code"].(string)
	grossAmountStr, _ := payload["gross_amount"].(string)
	signatureKey, _ := payload["signature_key"].(string)
	transactionStatus, _ := payload["transaction_status"].(string)
	transactionID, _ := payload["transaction_id"].(string)
	fraudStatus, _ := payload["fraud_status"].(string)

	if orderID == "" {
		return fmt.Errorf("%w: missing order_id", ErrInvalidRequest)
	}

	if !VerifyMidtransSignature(orderID, statusCode, grossAmountStr, signatureKey, s.serverKey) {
		return ErrInvalidSignature
	}

	order, err := s.repo.GetOrderByID(ctx, orderID)
	if err != nil {
		return err
	}

	reportedGross, err := strconv.ParseFloat(strings.TrimSpace(grossAmountStr), 64)
	if err != nil || math.Abs(reportedGross-order.GrossAmount) > 0.01 {
		return ErrAmountMismatch
	}

	targetStatus := mapMidtransTransactionStatus(transactionStatus, fraudStatus)
	return s.applyPaymentTransition(ctx, orderID, targetStatus, transactionID)
}

// GetOrderStatus returns the owner's order and issued tickets. If the order is
// still pending, it reconciles against Midtrans Core API (throttled per order)
// so tickets issue immediately even if the Midtrans webhook is delayed or
// unreachable in local development.
func (s *PaymentService) GetOrderStatus(ctx context.Context, orderID string, userID int) (*OrderStatusResponse, error) {
	statusResp, err := s.repo.GetOrderStatusWithTickets(ctx, orderID, userID)
	if err != nil {
		return nil, err
	}

	if statusResp.Status == "pending" && s.serverKey != "" && s.coreAPI != nil && s.shouldReconcile(orderID) {
		mtResp, mtErr := s.coreAPI.CheckTransaction(orderID)
		if mtErr != nil {
			// Midtrans returns 404 before the buyer picks a payment channel inside Snap.
			if mtErr.StatusCode != 404 {
				log.Printf("[WARN] payment: Midtrans CheckTransaction failed for %s (status %d): %s",
					orderID, mtErr.StatusCode, mtErr.GetMessage())
			}
			return statusResp, nil
		}

		if mtResp != nil && mtResp.OrderID == orderID {
			reportedGross, parseErr := strconv.ParseFloat(strings.TrimSpace(mtResp.GrossAmount), 64)
			if parseErr == nil && math.Abs(reportedGross-statusResp.GrossAmount) <= 0.01 {
				target := mapMidtransTransactionStatus(mtResp.TransactionStatus, mtResp.FraudStatus)
				if target != "pending" {
					if err := s.applyPaymentTransition(ctx, orderID, target, mtResp.TransactionID); err != nil {
						log.Printf("[ERROR] payment: reconciliation transition failed for %s -> %s: %v", orderID, target, err)
					} else {
						// Reload fresh order + newly minted tickets
						if refreshed, reloadErr := s.repo.GetOrderStatusWithTickets(ctx, orderID, userID); reloadErr == nil {
							return refreshed, nil
						}
					}
				}
			}
		}
	}

	return statusResp, nil
}

func (s *PaymentService) shouldReconcile(orderID string) bool {
	s.reconcileMu.Lock()
	defer s.reconcileMu.Unlock()
	now := time.Now()
	if len(s.lastReconcile) > 512 {
		for id, ts := range s.lastReconcile {
			if now.Sub(ts) >= reconcileMinInterval {
				delete(s.lastReconcile, id)
			}
		}
	}
	if last, ok := s.lastReconcile[orderID]; ok && now.Sub(last) < reconcileMinInterval {
		return false
	}
	s.lastReconcile[orderID] = now
	return true
}

func (s *PaymentService) clearReconcileThrottle(orderID string) {
	s.reconcileMu.Lock()
	delete(s.lastReconcile, orderID)
	s.reconcileMu.Unlock()
}

func (s *PaymentService) applyPaymentTransition(ctx context.Context, orderID, targetStatus, transactionID string) error {
	switch targetStatus {
	case "paid":
		newlyPaid, err := s.repo.SettleOrderPaid(ctx, orderID, transactionID)
		if err != nil {
			if !errors.Is(err, ErrSeatsNoLongerAvail) && !errors.Is(err, ErrInsufficientQuota) {
				return err
			}
			// Money was taken but the inventory is gone: flag for a manual refund.
			flagged, flagErr := s.repo.MarkOrderRefundPending(ctx, orderID, transactionID)
			if flagErr != nil {
				return flagErr
			}
			if !flagged {
				return err
			}
			log.Printf("[WARN] payment: order %s was paid but cannot be fulfilled (%v); flagged for manual refund", orderID, err)
			s.clearReconcileThrottle(orderID)
			return nil
		}
		s.clearReconcileThrottle(orderID)
		if newlyPaid && s.mailService != nil {
			s.dispatchETicketEmailAsync(orderID)
		}
		return nil
	case "expired", "failed":
		s.clearReconcileThrottle(orderID)
		return s.repo.MarkOrderTerminal(ctx, orderID, targetStatus, transactionID)
	case "refunded":
		s.clearReconcileThrottle(orderID)
		return s.repo.MarkOrderRefunded(ctx, orderID, transactionID)
	default:
		return nil
	}
}

func (s *PaymentService) dispatchETicketEmailAsync(orderID string) {
	go func() {
		detailsCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()

		details, err := s.repo.GetOrderDetailsForMail(detailsCtx, orderID)
		if err != nil {
			log.Printf("[PAYMENT E-TICKET ERROR] Failed to fetch order details for %s: %v", orderID, err)
			return
		}

		ticketURL := fmt.Sprintf("%s/orders/%s", s.frontendURL, orderID)
		if err := s.mailService.SendETicket(details.PurchaserEmail, details.EventTitle, details.DateVenue, ticketURL, details.TicketTier); err != nil {
			log.Printf("[PAYMENT E-TICKET ERROR] Failed to send E-Ticket for %s to %s: %v", orderID, details.PurchaserEmail, err)
		} else {
			log.Printf("[PAYMENT E-TICKET SUCCESS] E-Ticket dispatched for Order #%s to %s", orderID, details.PurchaserEmail)
		}
	}()
}
