package payment

import (
	"context"
	"errors"
	"time"
)

var (
	ErrInvalidRequest       = errors.New("invalid order request")
	ErrHoldExpired          = errors.New("seat hold not found or expired")
	ErrHoldForbidden        = errors.New("seat hold belongs to another account")
	ErrOrderNotFound        = errors.New("order not found")
	ErrInvalidSignature   = errors.New("invalid midtrans webhook signature")
	ErrAmountMismatch     = errors.New("transaction gross_amount does not match order")
	ErrSeatsNoLongerAvail = errors.New("one or more selected seats are no longer available")
	ErrInsufficientQuota  = errors.New("not enough remaining tickets in tier allocation")
	ErrOrderConflict      = errors.New("an order already exists for this seat hold")
)

// Order represents the database entity for the orders table.
type Order struct {
	ID                          string     `json:"id"`
	PurchaserID                 int        `json:"purchaser_id"`
	EventID                     int        `json:"event_id"`
	OrderType                   string     `json:"order_type"`
	Quantity                    int        `json:"quantity"`
	TicketFaceValueTotal        float64    `json:"ticket_face_value_total"`
	PlatformFeeRate             float64    `json:"platform_fee_rate"`
	PlatformFee                 float64    `json:"platform_fee"`
	PlatformFeePPN              float64    `json:"platform_fee_ppn"`
	GatewayFee                  float64    `json:"gateway_fee"`
	GatewayFeePPN               float64    `json:"gateway_fee_ppn"`
	PPNRate                     float64    `json:"ppn_rate"`
	EntertainmentTaxRate        float64    `json:"entertainment_tax_rate"`
	EntertainmentTaxAmount      float64    `json:"entertainment_tax_amount"`
	EntertainmentTaxPassedBuyer bool       `json:"entertainment_tax_passed_to_buyer"`
	GrossAmount                 float64    `json:"gross_amount"`
	NetAmount                   float64    `json:"net_amount"`
	PaymentProvider             string     `json:"payment_provider"`
	PaymentType                 string     `json:"payment_type"`
	ExternalTransactionID       string     `json:"external_transaction_id"`
	HoldToken                   string     `json:"hold_token"`
	SnapToken                   string     `json:"snap_token"`
	SnapRedirectURL             string     `json:"snap_redirect_url"`
	Status                      string     `json:"status"`
	ExpiresAt                   time.Time  `json:"expires_at"`
	PaidAt                      *time.Time `json:"paid_at,omitempty"`
}

// OrderItemInput describes one tier's authoritative quantity, unit price, and
// resolved event_seats_matrix IDs (empty for General Admission) persisted on
// order creation.
type OrderItemInput struct {
	TicketTierID  int
	TierName      string
	UnitPrice     float64
	Quantity      int
	SeatMatrixIDs []int
}

// HoldSnapshot is the server-resolved booking hold ready to turn into an Order.
type HoldSnapshot struct {
	HoldToken                   string
	UserID                      int
	EventID                     int
	EventTitle                  string
	EntertainmentTaxRate        float64
	EntertainmentTaxPassedBuyer bool
	Items                       []OrderItemInput
	TTL                         time.Duration
}

type PricingBreakdown struct {
	FaceValueTotal              float64
	PlatformFeeRate             float64
	PlatformFee                 float64
	PlatformFeePPN              float64
	GatewayFee                  float64
	GatewayFeePPN               float64
	PPNRate                     float64
	EntertainmentTaxRate        float64
	EntertainmentTaxAmount      float64
	EntertainmentTaxPassedBuyer bool
	GrossAmount                 float64
	NetAmount                   float64
}

type OrderMailDetails struct {
	PurchaserEmail string
	EventTitle     string
	DateVenue      string
	TicketTier     string
	TicketCode     string
}

type Repository interface {
	ResolveHoldForCheckout(ctx context.Context, holdToken string, userID int) (*HoldSnapshot, error)
	FindExistingOrderByHoldToken(ctx context.Context, holdToken string, userID int) (*Order, error)
	CreateOrderWithItems(ctx context.Context, order *Order, items []OrderItemInput) error
	UpdateOrderSnapToken(ctx context.Context, orderID string, snapToken string, redirectURL string) error
	DeletePendingOrder(ctx context.Context, orderID string) error
	SettleOrderPaid(ctx context.Context, orderID string, externalTransactionID string) (newlyPaid bool, err error)
	MarkOrderRefundPending(ctx context.Context, orderID string, externalTransactionID string) (flagged bool, err error)
	MarkOrderTerminal(ctx context.Context, orderID string, status string, externalTransactionID string) error
	MarkOrderRefunded(ctx context.Context, orderID string, externalTransactionID string) error
	GetOrderByID(ctx context.Context, orderID string) (*Order, error)
	GetOrderStatusWithTickets(ctx context.Context, orderID string, userID int) (*OrderStatusResponse, error)
	GetOrderDetailsForMail(ctx context.Context, orderID string) (*OrderMailDetails, error)
	GetUserForPayment(ctx context.Context, userID int) (email string, fullName string, err error)
}

type Service interface {
	GetPaymentConfig() PaymentConfigResponse
	CreateMidtransTransaction(ctx context.Context, userID int, req *CreateOrderRequest) (*CreateOrderResponse, error)
	HandleMidtransWebhook(ctx context.Context, payload map[string]interface{}) error
	GetOrderStatus(ctx context.Context, orderID string, userID int) (*OrderStatusResponse, error)
}
