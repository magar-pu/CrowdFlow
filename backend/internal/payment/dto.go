package payment

import "time"

type CreateOrderRequest struct {
	HoldToken     string     `json:"hold_token"`
	EventID       int        `json:"event_id"`
	PaymentMethod string     `json:"payment_method"`
	// CartItems is accepted for backwards payload compatibility only; prices,
	// tiers, seats, and quantities are resolved strictly from hold_token + DB.
	CartItems []CartItem `json:"cart_items,omitempty"`
}

type CartItem struct {
	CartItemID         string  `json:"cart_item_id"`
	TicketCategoryID   string  `json:"ticket_category_id"`
	TicketCategoryName string  `json:"ticket_category_name"`
	SaleChannel        string  `json:"sale_channel"`
	UnitFaceValue      float64 `json:"unit_face_value"`
	Quantity           int     `json:"quantity"`
	Currency           string  `json:"currency"`
}

type CreateOrderResponse struct {
	OrderID     string  `json:"order_id"`
	SnapToken   string  `json:"snap_token"`
	RedirectURL string  `json:"redirect_url,omitempty"`
	GrossAmount float64 `json:"gross_amount"`
}

type PaymentConfigResponse struct {
	Environment string `json:"environment"`
	SnapURL     string `json:"snap_url"`
	ClientKey   string `json:"client_key"`
}

type OrderTicketDTO struct {
	ID               string     `json:"id"`
	OrderID          string     `json:"orderId"`
	EventID          int        `json:"eventId"`
	EventName        string     `json:"eventName"`
	TicketTierID     int        `json:"ticketTierId"`
	TierName         string     `json:"tierName"`
	AttendeeFullName string     `json:"attendeeFullName"`
	AttendeeEmail    string     `json:"attendeeEmail"`
	TicketStatus     string     `json:"ticketStatus"`
	SeatLabel        string     `json:"seatLabel"`
	Row              string     `json:"row,omitempty"`
	SeatNumber       string     `json:"seatNumber,omitempty"`
	UnitPrice        float64    `json:"unitPrice"`
	EventStart       *time.Time `json:"eventStart,omitempty"`
	EventEnd         *time.Time `json:"eventEnd,omitempty"`
	VenueName        string     `json:"venueName,omitempty"`
	VenueCity        string     `json:"venueCity,omitempty"`
	CoverImageURL    string     `json:"coverImageUrl,omitempty"`
}

type OrderStatusResponse struct {
	OrderID        string           `json:"order_id"`
	EventID        int              `json:"event_id"`
	EventTitle     string           `json:"event_title"`
	EventStart     *time.Time       `json:"event_start,omitempty"`
	EventEnd       *time.Time       `json:"event_end,omitempty"`
	VenueName      string           `json:"venue_name,omitempty"`
	VenueCity      string           `json:"venue_city,omitempty"`
	CoverImageURL  string           `json:"cover_image_url,omitempty"`
	Status         string           `json:"status"`
	GrossAmount    float64          `json:"gross_amount"`
	NetAmount      float64          `json:"net_amount"`
	Quantity       int              `json:"quantity"`
	PurchaserEmail string           `json:"purchaser_email"`
	SnapToken      string           `json:"snap_token,omitempty"`
	ExpiresAt      *time.Time       `json:"expires_at,omitempty"`
	PaidAt         *time.Time       `json:"paid_at,omitempty"`
	Tickets        []OrderTicketDTO `json:"tickets"`
}
