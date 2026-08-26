package trade

import (
	"log/slog"
	"strings"

	"github.com/google/uuid"
)

// defaultAccountID is the single account this service manages today. The field
// exists so multi-account support needs no schema or interface change.
const defaultAccountID = "default"

// Service is the trading domain service. It owns order placement and the order
// read flows.
type Service struct {
	client         SpotClient
	repo           OrderRepository
	accountID      string
	allowedSymbols map[string]bool
	newID          func() string
	logger         *slog.Logger
}

// ServiceOption customises a Service.
type ServiceOption func(*Service)

// WithAccountID sets the account these orders belong to.
func WithAccountID(id string) ServiceOption {
	return func(s *Service) { s.accountID = id }
}

// WithIDGenerator replaces the client order id generator, which makes placements
// deterministic in tests.
func WithIDGenerator(f func() string) ServiceOption {
	return func(s *Service) { s.newID = f }
}

// WithLogger sets the logger. Order placement logs its parameters and its
// outcome: an order's symbol, side, and quantity are not secrets the way a
// withdrawal address is, and having them in the log is what makes a trading
// incident diagnosable.
func WithLogger(logger *slog.Logger) ServiceOption {
	return func(s *Service) { s.logger = logger }
}

// NewService builds a Service. allowedSymbols is required, not optional: it is
// the guard that stops an order reaching an unintended trading pair, so there is
// no constructor that omits it.
func NewService(client SpotClient, repo OrderRepository, allowedSymbols []string, opts ...ServiceOption) *Service {
	allowed := make(map[string]bool, len(allowedSymbols))
	for _, symbol := range allowedSymbols {
		allowed[strings.ToUpper(strings.TrimSpace(symbol))] = true
	}

	s := &Service{
		client:         client,
		repo:           repo,
		accountID:      defaultAccountID,
		allowedSymbols: allowed,
		newID:          newClientOrderID,
		logger:         slog.Default(),
	}
	for _, opt := range opts {
		opt(s)
	}
	return s
}

// newClientOrderID returns a dash-free UUID. Dashes are stripped for safety
// inside Binance parameters that may be comma- or delimiter-sensitive -- not
// because this package's own validation requires it: isSafeClientOrderID
// explicitly permits hyphens, and a standard 36-character UUID is well under
// maxClientOrderIDLen, so either would pass unmodified.
func newClientOrderID() string {
	return strings.ReplaceAll(uuid.NewString(), "-", "")
}
