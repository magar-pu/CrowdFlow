package ticket

import (
	"crowdflow-backend/internal/mail"
)

type TicketService struct {
	repo        Repository
	mailService mail.Service
}

func NewService(repo Repository, mailService mail.Service) *TicketService {
	return &TicketService{
		repo:        repo,
		mailService: mailService,
	}
}

func (s *TicketService) GetUserTickets(userID int) ([]*Ticket, error) {
	return s.repo.GetUserTickets(userID)
}

func (s *TicketService) GetTicketByID(ticketID string, userID int) (*Ticket, error) {
	return s.repo.GetTicketByID(ticketID, userID)
}

func (s *TicketService) GetTicketQR(ticketID string, userID int) (*TicketQRResponse, error) {
	// First verify ownership
	_, err := s.repo.GetTicketByID(ticketID, userID)
	if err != nil {
		return nil, err
	}

	return s.repo.GetOrCreateDynamicToken(ticketID)
}

func (s *TicketService) GetTicketVault(ticketID string, userID int) (*TicketVaultResponse, error) {
	return s.repo.GetTicketVaultData(ticketID, userID)
}
