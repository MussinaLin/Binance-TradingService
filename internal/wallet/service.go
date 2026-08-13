package wallet

import (
	"log/slog"
	"strings"

	"github.com/google/uuid"
)

// defaultAccountID is the single account this service manages today. The field
// exists so multi-account support needs no schema or interface change.
const defaultAccountID = "default"

// Service is the domain service. It owns the withdrawal submission flow and the
// deposit and withdrawal read flows.
type Service struct {
	client    CapitalClient
	repo      WithdrawRepository
	accountID string
	newID     func() string
	logger    *slog.Logger
}

// ServiceOption customises a Service.
type ServiceOption func(*Service)

// WithAccountID sets the account these submissions belong to.
func WithAccountID(id string) ServiceOption {
	return func(s *Service) { s.accountID = id }
}

// WithIDGenerator replaces the client order id generator, which makes submissions
// deterministic in tests.
func WithIDGenerator(f func() string) ServiceOption {
	return func(s *Service) { s.newID = f }
}

// WithLogger sets the logger used for best-effort bookkeeping failures that must
// not be silent but also must not mask the real error returned to the caller.
func WithLogger(logger *slog.Logger) ServiceOption {
	return func(s *Service) { s.logger = logger }
}

// NewService builds a Service.
func NewService(client CapitalClient, repo WithdrawRepository, opts ...ServiceOption) *Service {
	s := &Service{
		client:    client,
		repo:      repo,
		accountID: defaultAccountID,
		newID:     newClientOrderID,
		logger:    slog.Default(),
	}
	for _, opt := range opts {
		opt(s)
	}
	return s
}

// newClientOrderID returns a dash-free UUID. Dashes are stripped so the value is
// safe inside Binance's comma-separated idList and passes our own client order id
// validation.
func newClientOrderID() string {
	return strings.ReplaceAll(uuid.NewString(), "-", "")
}
