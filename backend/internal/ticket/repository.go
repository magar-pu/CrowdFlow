package ticket

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"fmt"
	"math/big"
	"time"
)

const (
	TimeWindowSeconds int64  = 600 // 10 minutes
	HMACSecretKey     string = "crowdflow_dynamic_qr_secret_key_2026"
)

type Repository interface {
	GetUserTickets(userID int) ([]*Ticket, error)
	GetTicketByID(ticketID string, userID int) (*Ticket, error)
	GetOrCreateDynamicToken(ticketID string) (*TicketQRResponse, error)
	GetTicketVaultData(ticketID string, userID int) (*TicketVaultResponse, error)
}

type PostgresRepository struct {
	db *sql.DB
}

func NewPostgresRepository(db *sql.DB) *PostgresRepository {
	return &PostgresRepository{db: db}
}

func generateBase32Secret() (string, error) {
	const charset = "ABCDEFGHIJKLMNOPQRSTUVWXYZ234567"
	b := make([]byte, 32)
	max := big.NewInt(int64(len(charset)))
	for i := range b {
		num, err := rand.Int(rand.Reader, max)
		if err != nil {
			return "", fmt.Errorf("failed to generate ticket secret: %w", err)
		}
		b[i] = charset[num.Int64()]
	}
	return string(b), nil
}

// Calculate 10-minute server time window
func getCurrentTimeWindow() int64 {
	return time.Now().Unix() / TimeWindowSeconds
}

// Calculate remaining seconds until current 10-minute window ends
func getRemainingSeconds() int {
	rem := TimeWindowSeconds - (time.Now().Unix() % TimeWindowSeconds)
	return int(rem)
}

// Generate deterministic HMAC token for (ticketID + timeWindow)
func generateTokenString(ticketID string, timeWindow int64) string {
	mac := hmac.New(sha256.New, []byte(HMACSecretKey))
	mac.Write([]byte(fmt.Sprintf("%s:%d", ticketID, timeWindow)))
	sig := hex.EncodeToString(mac.Sum(nil))[:32]
	return fmt.Sprintf("cf-tkn-%s-%s", ticketID[:8], sig)
}

func (r *PostgresRepository) GetUserTickets(userID int) ([]*Ticket, error) {
	query := `
		SELECT 
			t.id::text,
			t.order_id::text,
			tt.event_id,
			COALESCE(e.event_name, 'Unknown Event') as event_name,
			t.ticket_tier_id,
			tt.name as tier_name,
			t.attendee_full_name,
			t.attendee_email,
			COALESCE(t.attendee_phone, ''),
			COALESCE(t.attendee_nik, ''),
			t.ticket_status::text,
			t.unit_price,
			t.created_at,
			t.updated_at,
			COALESCE('Row ' || s.row_number || ' Seat ' || s.seat_number, 'General Admission') as seat_label,
			COALESCE(s.row_number::text, '') as row_number,
			COALESCE(s.seat_number::text, '') as seat_number,
			e.event_start,
			COALESCE(v.name, '') as venue_name,
			COALESCE(v.city, '') as venue_city,
			COALESCE(e.cover_image_url, '') as cover_image_url
		FROM tickets t
		JOIN orders o ON t.order_id = o.id
		JOIN ticket_tiers tt ON t.ticket_tier_id = tt.id
		LEFT JOIN events e ON tt.event_id = e.id
		LEFT JOIN venues v ON v.id = e.venue_id
		LEFT JOIN event_seats_matrix esm ON t.event_seats_matrix_id = esm.id
		LEFT JOIN seats s ON s.id = esm.seat_id
		WHERE o.purchaser_id = $1 AND o.status <> 'pending'
		ORDER BY t.created_at DESC
	`

	rows, err := r.db.Query(query, userID)
	if err != nil {
		return nil, fmt.Errorf("failed to query user tickets: %w", err)
	}
	defer rows.Close()

	var result []*Ticket
	for rows.Next() {
		t := &Ticket{}
		// events is LEFT JOINed, so a ticket whose event row is missing still
		// returns rather than failing the whole list.
		var eventStart sql.NullTime
		err := rows.Scan(
			&t.ID,
			&t.OrderID,
			&t.EventID,
			&t.EventName,
			&t.TicketTierID,
			&t.TierName,
			&t.AttendeeFullName,
			&t.AttendeeEmail,
			&t.AttendeePhone,
			&t.AttendeeNik,
			&t.TicketStatus,
			&t.UnitPrice,
			&t.CreatedAt,
			&t.UpdatedAt,
			&t.SeatLabel,
			&t.Row,
			&t.SeatNumber,
			&eventStart,
			&t.VenueName,
			&t.VenueCity,
			&t.CoverImageURL,
		)
		if err != nil {
			return nil, err
		}
		if eventStart.Valid {
			t.EventStart = &eventStart.Time
		}
		result = append(result, t)
	}

	return result, nil
}

func (r *PostgresRepository) GetTicketByID(ticketID string, userID int) (*Ticket, error) {
	query := `
		SELECT 
			t.id::text,
			t.order_id::text,
			tt.event_id,
			COALESCE(e.event_name, 'Unknown Event') as event_name,
			t.ticket_tier_id,
			tt.name as tier_name,
			t.attendee_full_name,
			t.attendee_email,
			COALESCE(t.attendee_phone, ''),
			COALESCE(t.attendee_nik, ''),
			t.ticket_status::text,
			t.unit_price,
			t.created_at,
			t.updated_at,
			COALESCE('Row ' || s.row_number || ' Seat ' || s.seat_number, 'General Admission') as seat_label,
			COALESCE(s.row_number::text, '') as row_number,
			COALESCE(s.seat_number::text, '') as seat_number,
			e.event_start,
			COALESCE(v.name, '') as venue_name,
			COALESCE(v.city, '') as venue_city,
			COALESCE(e.cover_image_url, '') as cover_image_url
		FROM tickets t
		JOIN orders o ON t.order_id = o.id
		JOIN ticket_tiers tt ON t.ticket_tier_id = tt.id
		LEFT JOIN events e ON tt.event_id = e.id
		LEFT JOIN venues v ON v.id = e.venue_id
		LEFT JOIN event_seats_matrix esm ON t.event_seats_matrix_id = esm.id
		LEFT JOIN seats s ON s.id = esm.seat_id
		WHERE t.id = $1 AND o.purchaser_id = $2 AND o.status = 'paid'
	`

	t := &Ticket{}
	var eventStart sql.NullTime
	err := r.db.QueryRow(query, ticketID, userID).Scan(
		&t.ID,
		&t.OrderID,
		&t.EventID,
		&t.EventName,
		&t.TicketTierID,
		&t.TierName,
		&t.AttendeeFullName,
		&t.AttendeeEmail,
		&t.AttendeePhone,
		&t.AttendeeNik,
		&t.TicketStatus,
		&t.UnitPrice,
		&t.CreatedAt,
		&t.UpdatedAt,
		&t.SeatLabel,
		&t.Row,
		&t.SeatNumber,
		&eventStart,
		&t.VenueName,
		&t.VenueCity,
		&t.CoverImageURL,
	)
	if err != nil {
		return nil, fmt.Errorf("ticket not found or access denied")
	}
	if eventStart.Valid {
		t.EventStart = &eventStart.Time
	}

	return t, nil
}

func (r *PostgresRepository) GetOrCreateDynamicToken(ticketID string) (*TicketQRResponse, error) {
	window := getCurrentTimeWindow()
	remSeconds := getRemainingSeconds()
	windowEndTime := time.Unix((window+1)*TimeWindowSeconds, 0)

	// Check if active token exists in DB for current time window
	var secureToken string
	err := r.db.QueryRow(`
		SELECT secure_token 
		FROM ticket_tokens 
		WHERE ticket_id = $1 AND time_window = $2 AND is_current = true
	`, ticketID, window).Scan(&secureToken)

	if err == nil && secureToken != "" {
		return &TicketQRResponse{
			TicketID:         ticketID,
			SecureToken:      secureToken,
			TimeWindow:       window,
			RefreshInSeconds: remSeconds,
			ExpiredAt:        windowEndTime.Format(time.RFC3339),
		}, nil
	}

	// Generate new token for this 10-minute window
	newToken := generateTokenString(ticketID, window)

	tx, err := r.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	// Deactivate old tokens for this ticket
	_, _ = tx.Exec("UPDATE ticket_tokens SET is_current = false WHERE ticket_id = $1", ticketID)

	// Insert new current token
	_, err = tx.Exec(`
		INSERT INTO ticket_tokens (ticket_id, secure_token, time_window, is_current, issued_at, expired_at)
		VALUES ($1, $2, $3, true, NOW(), $4)
		ON CONFLICT (secure_token) DO UPDATE SET is_current = true
	`, ticketID, newToken, window, windowEndTime)
	if err != nil {
		return nil, fmt.Errorf("failed to save ticket token: %w", err)
	}

	// Also insert into qr history
	_, _ = tx.Exec(`
		INSERT INTO ticket_qr_history (ticket_id, token, time_window, reason, created_at, expired_at)
		VALUES ($1, $2, $3, 'rotation_10m', NOW(), $4)
	`, ticketID, newToken, window, windowEndTime)

	// Update tickets.qr_signature for backwards compatibility
	_, _ = tx.Exec("UPDATE tickets SET qr_signature = $1, updated_at = NOW() WHERE id = $2", newToken, ticketID)

	if err := tx.Commit(); err != nil {
		return nil, err
	}

	return &TicketQRResponse{
		TicketID:         ticketID,
		SecureToken:      newToken,
		TimeWindow:       window,
		RefreshInSeconds: remSeconds,
		ExpiredAt:        windowEndTime.Format(time.RFC3339),
	}, nil
}

func (r *PostgresRepository) GetTicketVaultData(ticketID string, userID int) (*TicketVaultResponse, error) {
	if userID <= 0 {
		return nil, fmt.Errorf("unauthorized: valid user ID is required")
	}

	query := `
		SELECT 
			t.id::text,
			t.order_id::text,
			tt.event_id,
			COALESCE(e.event_name, 'Unknown Event') as event_name,
			tt.name as tier_name,
			t.attendee_full_name,
			t.attendee_email,
			COALESCE('Row ' || s.row_number || ' Seat ' || s.seat_number, 'General Admission') as seat_label,
			COALESCE(s.row_number::text, '') as row_number,
			COALESCE(s.seat_number::text, '') as seat_number,
			COALESCE(v.name, '') as venue_name,
			COALESCE(v.city, '') as venue_city,
			COALESCE(to_char(e.event_start AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS"Z"'), '') as event_start,
			COALESCE(e.cover_image_url, '') as cover_image_url,
			t.ticket_status::text,
			COALESCE(t.secret_key, '') as secret_key,
			COALESCE(to_char(e.event_end AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS"Z"'), to_char((e.event_start + INTERVAL '1 day') AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS"Z"'), '') as event_end_time
		FROM tickets t
		JOIN orders o ON t.order_id = o.id
		JOIN ticket_tiers tt ON t.ticket_tier_id = tt.id
		LEFT JOIN events e ON tt.event_id = e.id
		LEFT JOIN venues v ON v.id = e.venue_id
		LEFT JOIN event_seats_matrix esm ON t.event_seats_matrix_id = esm.id
		LEFT JOIN seats s ON s.id = esm.seat_id
		WHERE t.id::text = $1 AND o.purchaser_id = $2 AND o.status = 'paid' AND t.ticket_status IN ('issued', 'ready')
		LIMIT 1
	`

	resp := &TicketVaultResponse{}
	err := r.db.QueryRow(query, ticketID, userID).Scan(
		&resp.TicketID,
		&resp.OrderID,
		&resp.EventID,
		&resp.EventName,
		&resp.TierName,
		&resp.AttendeeFullName,
		&resp.AttendeeEmail,
		&resp.SeatLabel,
		&resp.Row,
		&resp.SeatNumber,
		&resp.VenueName,
		&resp.VenueCity,
		&resp.EventStart,
		&resp.CoverImageURL,
		&resp.TicketStatus,
		&resp.SecretKey,
		&resp.EventEndTime,
	)

	if err != nil {
		return nil, fmt.Errorf("ticket not found or access denied")
	}

	if resp.SecretKey == "" {
		newSecret, genErr := generateBase32Secret()
		if genErr != nil {
			return nil, genErr
		}
		var persistedSecret string
		if err := r.db.QueryRow(`
			UPDATE tickets
			SET secret_key = COALESCE(NULLIF(secret_key, ''), $1), updated_at = NOW()
			WHERE id = $2
			RETURNING secret_key
		`, newSecret, resp.TicketID).Scan(&persistedSecret); err != nil {
			return nil, fmt.Errorf("failed to persist ticket secret: %w", err)
		}
		resp.SecretKey = persistedSecret
	}

	resp.TOTPIntervalSeconds = 30
	return resp, nil
}
