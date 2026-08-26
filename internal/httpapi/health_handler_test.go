package httpapi

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type fakePinger struct{ err error }

func (f fakePinger) Ping(context.Context) error { return f.err }

func discardLogger() *slog.Logger {
	return slog.New(slog.NewJSONHandler(io.Discard, nil))
}

func newTestRouter(t *testing.T, svc WalletService, pinger Pinger) *gin.Engine {
	t.Helper()
	gin.SetMode(gin.TestMode)
	return NewRouter(svc, &fakeTradeService{}, pinger, discardLogger())
}

func TestHealthzIsAlwaysOK(t *testing.T) {
	// Liveness must not depend on the database: a dead database should not get
	// the container killed and restarted in a loop.
	router := newTestRouter(t, nil, fakePinger{err: errors.New("db down")})

	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/healthz", nil))

	assert.Equal(t, http.StatusOK, rec.Code)
	assert.Contains(t, rec.Body.String(), "ok")
}

func TestReadyzChecksTheDatabase(t *testing.T) {
	router := newTestRouter(t, nil, fakePinger{})

	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/readyz", nil))

	assert.Equal(t, http.StatusOK, rec.Code)
}

func TestReadyzFailsWhenDatabaseIsUnreachable(t *testing.T) {
	router := newTestRouter(t, nil, fakePinger{err: errors.New("connection refused")})

	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/readyz", nil))

	assert.Equal(t, http.StatusServiceUnavailable, rec.Code)
	assert.NotContains(t, rec.Body.String(), "connection refused",
		"readiness reports unreadiness, not database internals")
}

func TestRequestIDIsEchoed(t *testing.T) {
	router := newTestRouter(t, nil, fakePinger{})

	req := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	req.Header.Set(headerRequestID, "caller-supplied-id")

	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	assert.Equal(t, "caller-supplied-id", rec.Header().Get(headerRequestID))
}

func TestRequestIDIsGeneratedWhenAbsent(t *testing.T) {
	router := newTestRouter(t, nil, fakePinger{})

	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/healthz", nil))

	assert.NotEmpty(t, rec.Header().Get(headerRequestID))
}

func TestUnknownRouteReturnsErrorEnvelope(t *testing.T) {
	router := newTestRouter(t, nil, fakePinger{})

	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/v1/nope", nil))

	require.Equal(t, http.StatusNotFound, rec.Code)
	assert.Contains(t, rec.Body.String(), "not_found",
		"even a 404 uses the standard envelope so callers parse one shape")
}
