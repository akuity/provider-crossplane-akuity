//go:build acc

package acceptance_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"
)

type eventuallySuite struct{ suite.Suite }

func TestEventually(t *testing.T) { suite.Run(t, new(eventuallySuite)) }

func (s *eventuallySuite) TestLateSuccessFails() {
	ctx, cancel := context.WithTimeout(s.T().Context(), 10*time.Millisecond)
	defer cancel()
	err := eventually(ctx, func(ctx context.Context, _ require.TestingT) {
		<-ctx.Done()
	})
	s.ErrorIs(err, context.DeadlineExceeded)
}

func (s *eventuallySuite) TestCancelledContextSkipsCheck() {
	ctx, cancel := context.WithCancel(s.T().Context())
	cancel()
	called := false
	err := eventually(ctx, func(context.Context, require.TestingT) { called = true })
	s.ErrorIs(err, context.Canceled)
	s.False(called)
}

func (s *eventuallySuite) TestCancelsBlockedRequest() {
	ctx, cancel := context.WithTimeout(s.T().Context(), 5*time.Second)
	defer cancel()
	server := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		cancel()
		<-r.Context().Done()
	}))
	defer server.Close()
	err := eventually(ctx, func(ctx context.Context, c require.TestingT) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, server.URL, nil)
		require.NoError(c, err)
		resp, err := server.Client().Do(req)
		if resp != nil {
			defer resp.Body.Close()
		}
		require.NoError(c, err)
	})
	s.ErrorIs(err, context.Canceled)
}

func (s *eventuallySuite) TestRetriesFailedAssertion() {
	ctx, cancel := context.WithTimeout(s.T().Context(), 5*time.Second)
	defer cancel()
	calls, passed := 0, 0
	err := eventually(ctx, func(ctx context.Context, c require.TestingT) {
		_, bounded := ctx.Deadline()
		require.True(c, bounded)
		calls++
		require.Equal(c, 2, calls)
		passed++
	})
	s.NoError(err)
	s.Equal(2, calls)
	s.Equal(1, passed)
}
