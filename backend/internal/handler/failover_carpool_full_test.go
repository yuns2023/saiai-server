//go:build unit

package handler

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

// Local carpool "devices full" refusals do not consume the account switch
// budget (more full carpool accounts than the budget, plus a pool-mode relay
// answering a 403 with x-should-retry: false, used up the 10 switches before
// an account with free device slots further down was ever tried).

func carpoolFullErr() *service.UpstreamFailoverError {
	// What claudeOAuthAccountFailoverError builds for a full registry.
	return &service.UpstreamFailoverError{
		StatusCode:   http.StatusTooManyRequests,
		ResponseBody: []byte(`{"type":"error","error":{"type":"rate_limit_error","message":"full"}}`),
		Cause:        service.ErrClaudeOAuthCarpoolDevicesFull,
	}
}

// countingUpstream is one account's upstream: it counts the requests it
// actually receives and answers with a fixed status and headers.
type countingUpstream struct {
	mu      sync.Mutex
	calls   int
	status  int
	headers map[string]string
	// seq: statuses (no extra headers) answered before falling back to
	// status/headers, one per request.
	seq []int
}

func (u *countingUpstream) count() int {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.calls
}

func (u *countingUpstream) set(status int, headers map[string]string) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.status, u.headers = status, headers
}

func (u *countingUpstream) serve(w http.ResponseWriter, r *http.Request) {
	u.mu.Lock()
	u.calls++
	status, headers := u.status, u.headers
	if len(u.seq) > 0 {
		status, headers = u.seq[0], nil
		u.seq = u.seq[1:]
	}
	u.mu.Unlock()
	_, _ = io.Copy(io.Discard, r.Body)
	for k, v := range headers {
		w.Header().Set(k, v)
	}
	w.Header().Set("Content-Type", "application/json")
	if status == http.StatusOK {
		_, _ = w.Write([]byte(`{"id":"msg_1","type":"message","role":"assistant","model":"` + entrypointModel + `","content":[{"type":"text","text":"ok"}],"stop_reason":"end_turn","stop_sequence":null,"usage":{"input_tokens":3,"output_tokens":1}}`))
		return
	}
	w.WriteHeader(status)
	_, _ = w.Write([]byte(`{"type":"error","error":{"type":"permission_error","message":"Claude Code device limit reached for your account"}}`))
}

// simAccount: a candidate of the simulated group, in selection order. A
// local refusal (full registry, market invalidation) never reaches an
// upstream; a real account is forwarded through GatewayService.Forward to
// its own counting upstream.
type simAccount struct {
	id       int64
	local    func() *service.UpstreamFailoverError
	upstream *countingUpstream
	account  *service.Account
	gone     bool // unschedulable: the selector skips it
}

type carpoolSim struct {
	t        *testing.T
	harness  *entrypointHarness
	accounts []*simAccount
	attempts map[int64]int
	// onBackoff runs after each 503 backoff (an account recovering or
	// disappearing while the handler waited).
	onBackoff func()
}

func newCarpoolSim(t *testing.T) *carpoolSim {
	t.Helper()
	groups := map[int64]*service.Group{entrypointGroupA: anthropicGroup(entrypointGroupA, service.ClaudeEntrypointPolicyOff)}
	return &carpoolSim{t: t, harness: newEntrypointHarness(t, groups, entrypointGroupA), attempts: map[int64]int{}}
}

func (s *carpoolSim) addLocal(id int64, local func() *service.UpstreamFailoverError) *simAccount {
	a := &simAccount{id: id, local: local}
	s.accounts = append(s.accounts, a)
	return a
}

func (s *carpoolSim) addUpstream(id int64, status int, headers map[string]string, poolMode bool) *simAccount {
	u := &countingUpstream{status: status, headers: headers}
	srv := httptest.NewServer(http.HandlerFunc(u.serve))
	s.t.Cleanup(srv.Close)
	creds := map[string]any{"api_key": "TEST_ONLY_UPSTREAM", "base_url": srv.URL}
	if poolMode {
		creds["pool_mode"] = true
	}
	a := &simAccount{id: id, upstream: u, account: &service.Account{ID: id, Name: "TEST_ONLY_SIM", Platform: service.PlatformAnthropic,
		Type: service.AccountTypeAPIKey, Status: service.StatusActive, Schedulable: true, Concurrency: 5, Priority: 1,
		GroupIDs: []int64{entrypointGroupA}, Credentials: creds}}
	s.accounts = append(s.accounts, a)
	return a
}

type simOutcome struct {
	rec        *httptest.ResponseRecorder
	fs         *FailoverState
	successID  int64
	exhausted  bool
	backoffs   int
	lastStatus int
}

// run mirrors the Messages failover loop (gateway_handler.go): select the
// first candidate not excluded; on an empty selection with failures, ask
// HandleSelectionExhausted; forward with the current switch count; hand
// every UpstreamFailoverError to HandleFailoverError.
func (s *carpoolSim) run(maxSwitches int, hasBoundSession bool) simOutcome {
	t := s.t
	t.Helper()
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
	body := []byte(`{"model":"` + entrypointModel + `","stream":false,"max_tokens":16,"messages":[{"role":"user","content":"hi"}]}`)
	parsed, err := service.ParseGatewayRequest(body, service.PlatformAnthropic)
	require.NoError(t, err)

	fs := NewFailoverState(maxSwitches, hasBoundSession)
	out := simOutcome{rec: rec, fs: fs}
	h := &GatewayHandler{}
	for iter := 0; iter < 200; iter++ {
		var picked *simAccount
		for _, a := range s.accounts {
			if _, failed := fs.FailedAccountIDs[a.id]; !failed && !a.gone {
				picked = a
				break
			}
		}
		if picked == nil {
			require.NotEmpty(t, fs.FailedAccountIDs, "first selection empty")
			if fs.HandleSelectionExhausted(c.Request.Context()) == FailoverContinue {
				out.backoffs++
				if s.onBackoff != nil {
					s.onBackoff()
				}
				continue
			}
			out.exhausted = true
			h.handleFailoverExhausted(c, fs.LastFailoverErr, service.PlatformAnthropic, false)
			out.lastStatus = rec.Code
			return out
		}
		s.attempts[picked.id]++
		var failoverErr *service.UpstreamFailoverError
		if picked.local != nil {
			failoverErr = picked.local()
		} else {
			ctx := service.WithAccountSwitchCount(c.Request.Context(), fs.SwitchCount, false)
			_, ferr := s.harness.handler.gatewayService.Forward(ctx, c, picked.account, parsed)
			if ferr == nil {
				out.successID = picked.id
				return out
			}
			require.True(t, errors.As(ferr, &failoverErr), "unexpected forward error: %v", ferr)
		}
		switch fs.HandleFailoverError(c.Request.Context(), &mockTempUnscheduler{}, picked.id, service.PlatformAnthropic, failoverErr) {
		case FailoverContinue:
			continue
		case FailoverExhausted:
			out.exhausted = true
			h.handleFailoverExhausted(c, fs.LastFailoverErr, service.PlatformAnthropic, false)
			out.lastStatus = rec.Code
			return out
		default:
			t.Fatal("canceled")
		}
	}
	t.Fatal("simulation did not terminate")
	return out
}

var noRetryFalse = map[string]string{"x-should-retry": "false"}

// More full carpool accounts than the budget, the pool-mode relay in the
// middle (403 + x-should-retry: false), an account with free slots last.
func TestCarpoolFull_FullAccountsBeyondBudgetThenRelayThenFree(t *testing.T) {
	sim := newCarpoolSim(t)
	for id := int64(1); id <= 5; id++ {
		sim.addLocal(id, carpoolFullErr)
	}
	relay := sim.addUpstream(9001, http.StatusForbidden, noRetryFalse, true)
	for id := int64(6); id <= 11; id++ {
		sim.addLocal(id, carpoolFullErr)
	}
	unlimited := sim.addUpstream(9002, http.StatusOK, nil, false)

	out := sim.run(10, false)
	require.Equal(t, int64(9002), out.successID)
	require.Equal(t, 1, relay.upstream.count(), "x-should-retry: false stops every same-account retry")
	require.Equal(t, 1, unlimited.upstream.count())
	require.Equal(t, 1, out.fs.SwitchCount, "only the relay's real failure consumes the budget")
	for id := int64(1); id <= 11; id++ {
		require.Equal(t, 1, sim.attempts[id], "account %d", id)
	}
	require.Empty(t, out.rec.Header().Get("x-should-retry"), "the relay's header never reaches the client")
}

// Control: without the header the relay keeps the existing pool retries.
func TestCarpoolFull_RelayWithoutNoRetryHeaderKeepsPoolRetries(t *testing.T) {
	sim := newCarpoolSim(t)
	sim.addLocal(1, carpoolFullErr)
	relay := sim.addUpstream(9001, http.StatusForbidden, nil, true)
	sim.addUpstream(9002, http.StatusOK, nil, false)

	out := sim.run(10, false)
	require.Equal(t, int64(9002), out.successID)
	require.Equal(t, 1+maxSameAccountRetries, relay.upstream.count())
	require.Equal(t, 1, out.fs.SwitchCount)
}

// All candidates full: the existing 429 "no free device slots" message.
func TestCarpoolFull_AllFullKeepsDevicesFullMessage(t *testing.T) {
	sim := newCarpoolSim(t)
	for id := int64(1); id <= 15; id++ {
		sim.addLocal(id, carpoolFullErr)
	}
	start := time.Now()
	out := sim.run(10, false)
	require.True(t, out.exhausted)
	require.Less(t, time.Since(start), time.Second, "no backoff for full registries")
	require.Equal(t, http.StatusTooManyRequests, out.lastStatus)
	require.Contains(t, out.rec.Body.String(), "No available Claude OAuth carpool account has free device slots")
	require.Zero(t, out.fs.SwitchCount)
	require.Len(t, out.fs.FailedAccountIDs, 15, "every full account is tried once, beyond MaxSwitches")
}

// Real failures are still capped at MaxSwitches (pre-existing), full
// registries interleaved do not change that cap.
func TestCarpoolFull_RealFailuresStillCapped(t *testing.T) {
	sim := newCarpoolSim(t)
	var real []*simAccount
	for id := int64(1); id <= 15; id++ {
		sim.addLocal(100+id, carpoolFullErr)
		real = append(real, sim.addUpstream(id, http.StatusForbidden, nil, false))
	}
	out := sim.run(10, false)
	require.True(t, out.exhausted)
	require.Equal(t, 10, out.fs.SwitchCount)
	tried := 0
	for _, a := range real {
		tried += a.upstream.count()
	}
	require.Equal(t, 11, tried, "first attempt + 10 switches")
}

// Full → real 503 → backoff: the 503 account recovers after the backoff.
func TestCarpoolFull_BackoffKeepsFullExcluded_Recovers(t *testing.T) {
	t.Parallel()
	sim := newCarpoolSim(t)
	sim.addLocal(1, carpoolFullErr)
	// The 503 account answers 503 to the first attempt (and to the one-time
	// same-account 5xx replay: SwitchCount is still 0 after a local
	// refusal), then recovers while the request backs off.
	busy := sim.addUpstream(2, http.StatusServiceUnavailable, nil, false)
	sim.onBackoff = func() { busy.upstream.set(http.StatusOK, nil) }
	out := sim.run(10, false)
	require.Equal(t, int64(2), out.successID)
	require.Equal(t, 1, out.backoffs)
	require.Equal(t, 1, sim.attempts[1], "the full account stays excluded across the backoff")
	require.Equal(t, 3, busy.upstream.count(), "503, its one-time same-account replay, then success")
}

// Full → real 503 → backoff: the 503 account is gone after the backoff; the
// request ends with its error instead of backing off again.
func TestCarpoolFull_BackoffThenSecondExhaustionEnds(t *testing.T) {
	t.Parallel()
	sim := newCarpoolSim(t)
	sim.addLocal(1, carpoolFullErr)
	sim.addLocal(2, func() *service.UpstreamFailoverError {
		return &service.UpstreamFailoverError{StatusCode: 503, MarketInvalidated: true}
	})
	busy := sim.addUpstream(3, http.StatusServiceUnavailable, nil, false)
	sim.onBackoff = func() { busy.gone = true }
	start := time.Now()
	out := sim.run(10, false)
	elapsed := time.Since(start)
	require.True(t, out.exhausted)
	require.Equal(t, 1, out.backoffs)
	require.Less(t, elapsed, 2*singleAccountBackoffDelay, "no second 2 s wait")
	require.Equal(t, http.StatusServiceUnavailable, out.fs.LastFailoverErr.StatusCode)
	require.Equal(t, 1, sim.attempts[1])
	require.Equal(t, 1, sim.attempts[2])
}

// A sticky-bound session whose account is full keeps cache-read billing on
// the account that serves it.
func TestCarpoolFull_BoundSessionKeepsForceCacheBilling(t *testing.T) {
	sim := newCarpoolSim(t)
	sim.addLocal(1, carpoolFullErr)
	sim.addUpstream(2, http.StatusOK, nil, false)
	out := sim.run(10, true)
	require.Equal(t, int64(2), out.successID)
	require.True(t, out.fs.ForceCacheBilling)
	require.Zero(t, out.fs.SwitchCount)
}

// The relay's x-should-retry: false never reaches the client, neither on the
// next account's success nor on its error.
func TestCarpoolFull_NoRetryHeaderDoesNotLeak(t *testing.T) {
	t.Parallel()
	sim := newCarpoolSim(t)
	sim.addUpstream(9001, http.StatusForbidden, noRetryFalse, true)
	next := sim.addUpstream(2, http.StatusServiceUnavailable, nil, false)
	out := sim.run(1, false)
	require.True(t, out.exhausted)
	require.Equal(t, 1, next.upstream.count(), "a switched account gets no 5xx replay")
	require.Empty(t, out.rec.Header().Get("x-should-retry"))
}

func TestFailoverCarpoolFullBudget(t *testing.T) {
	ctx := context.Background()
	t.Run("after the budget is used up a full account is still excluded", func(t *testing.T) {
		fs := NewFailoverState(1, false)
		require.Equal(t, FailoverContinue, fs.HandleFailoverError(ctx, &mockTempUnscheduler{}, 1, service.PlatformAnthropic, newTestFailoverErr(403, false, false)))
		require.Equal(t, 1, fs.SwitchCount)
		require.Equal(t, FailoverContinue, fs.HandleFailoverError(ctx, &mockTempUnscheduler{}, 2, service.PlatformAnthropic, carpoolFullErr()))
		require.Equal(t, 1, fs.SwitchCount)
		require.Contains(t, fs.FailedAccountIDs, int64(2))
		require.Same(t, fs.LastFailoverErr.Cause, service.ErrClaudeOAuthCarpoolDevicesFull)
		// The next real failure still ends the request.
		require.Equal(t, FailoverExhausted, fs.HandleFailoverError(ctx, &mockTempUnscheduler{}, 3, service.PlatformAnthropic, newTestFailoverErr(403, false, false)))
	})
	t.Run("same text from a remote upstream is a real failure", func(t *testing.T) {
		fs := NewFailoverState(1, false)
		remote := &service.UpstreamFailoverError{StatusCode: 429,
			ResponseBody: []byte(`{"type":"error","error":{"type":"rate_limit_error","message":"No available Claude OAuth carpool account has free device slots. Please retry later or contact your administrator."}}`)}
		require.Equal(t, FailoverContinue, fs.HandleFailoverError(ctx, &mockTempUnscheduler{}, 1, service.PlatformAnthropic, remote))
		require.Equal(t, 1, fs.SwitchCount)
	})
	t.Run("single-device and pinned full do not match", func(t *testing.T) {
		for _, cause := range []error{service.ErrClaudeOAuthSingleDeviceAdmissionFull, service.ErrClaudeOAuthPinnedDevicesFull, errors.New("claude oauth carpool devices full")} {
			fs := NewFailoverState(5, false)
			fs.HandleFailoverError(ctx, &mockTempUnscheduler{}, 1, service.PlatformAnthropic, &service.UpstreamFailoverError{StatusCode: 429, Cause: cause})
			require.Equal(t, 1, fs.SwitchCount, "%v", cause)
		}
	})
	t.Run("market precedence unchanged", func(t *testing.T) {
		fs := NewFailoverState(5, false)
		fs.HandleFailoverError(ctx, &mockTempUnscheduler{}, 1, service.PlatformAnthropic, &service.UpstreamFailoverError{StatusCode: 503, MarketInvalidated: true})
		fs.HandleFailoverError(ctx, &mockTempUnscheduler{}, 2, service.PlatformAnthropic, carpoolFullErr())
		require.False(t, fs.OnlyMarketInvalidated())
		require.True(t, fs.MarketInvalidatedSeen)
		require.Zero(t, fs.SwitchCount)
	})
	t.Run("same-account retry not consulted for a full account", func(t *testing.T) {
		fs := NewFailoverState(5, false)
		e := carpoolFullErr()
		e.RetryableOnSameAccount = true
		unsched := &mockTempUnscheduler{}
		require.Equal(t, FailoverContinue, fs.HandleFailoverError(ctx, unsched, 1, service.PlatformAnthropic, e))
		require.Zero(t, fs.SameAccountRetryCount[1])
		require.Empty(t, unsched.calls)
	})
}

// An upstream that refused a retry stays excluded across a 503 backoff: the
// 503 account recovers and serves, the relay gets exactly one request.
func TestCarpoolFull_RefusedRetryStaysExcludedAcrossBackoff(t *testing.T) {
	t.Parallel()
	sim := newCarpoolSim(t)
	sim.addLocal(1, carpoolFullErr)
	relay := sim.addUpstream(9001, http.StatusForbidden, noRetryFalse, true)
	busy := sim.addUpstream(3, http.StatusServiceUnavailable, nil, false)
	sim.onBackoff = func() { busy.upstream.set(http.StatusOK, nil) }
	out := sim.run(10, false)
	require.Equal(t, int64(3), out.successID)
	require.Equal(t, 1, out.backoffs)
	require.Equal(t, 1, relay.upstream.count())
	require.Equal(t, 1, sim.attempts[1])
	require.Equal(t, 2, out.fs.SwitchCount, "the relay and the 503 are real failures")
}

// The production exhaustion writer after a reselection: a full registry with
// accounts skipped for the model's own usage limit names that limit.
func TestCarpoolFull_ExhaustedAfterSelectionNamesModelLimit(t *testing.T) {
	gin.SetMode(gin.TestMode)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
	fs := NewFailoverState(1, false)
	ctx := context.Background()
	fs.HandleFailoverError(ctx, &mockTempUnscheduler{}, 1, service.PlatformAnthropic, newTestFailoverErr(403, false, false))
	fs.HandleFailoverError(ctx, &mockTempUnscheduler{}, 2, service.PlatformAnthropic, carpoolFullErr())
	require.Equal(t, FailoverExhausted, fs.HandleSelectionExhausted(ctx))
	selErr := &service.SelectionFailureError{RequestedModel: "claude-fable-5-2", ModelRateLimited: 2, ModelRateLimitMinRemaining: 3 * time.Hour}
	(&GatewayHandler{}).handleFailoverExhaustedAfterSelection(c, fs.LastFailoverErr, selErr, service.PlatformAnthropic, false)
	require.Equal(t, http.StatusTooManyRequests, rec.Code)
	require.Contains(t, rec.Body.String(), service.ClaudeOAuthCarpoolDevicesFullModelLimitedMessage("claude-fable-5-2", 3*time.Hour))
}

// Without market: local full registry + real 503; the 503 account is gone
// after the backoff. One backoff, the second exhaustion ends at once.
func TestCarpoolFull_FullThen503GoneEndsAfterOneBackoff(t *testing.T) {
	t.Parallel()
	sim := newCarpoolSim(t)
	sim.addLocal(1, carpoolFullErr)
	busy := sim.addUpstream(3, http.StatusServiceUnavailable, nil, false)
	sim.onBackoff = func() { busy.gone = true }
	start := time.Now()
	out := sim.run(10, false)
	require.True(t, out.exhausted)
	require.Equal(t, 1, out.backoffs)
	require.Less(t, time.Since(start), 2*singleAccountBackoffDelay, "no second 2 s wait")
	require.Equal(t, http.StatusServiceUnavailable, out.fs.LastFailoverErr.StatusCode)
	require.Equal(t, 1, sim.attempts[1])
}

// Without market: relay veto (403 + x-should-retry: false) + real 503; the
// 503 account is gone after the backoff. One backoff, then the request ends.
func TestCarpoolFull_RelayVetoThen503GoneEndsAfterOneBackoff(t *testing.T) {
	t.Parallel()
	sim := newCarpoolSim(t)
	relay := sim.addUpstream(9001, http.StatusForbidden, noRetryFalse, true)
	busy := sim.addUpstream(3, http.StatusServiceUnavailable, nil, false)
	sim.onBackoff = func() { busy.gone = true }
	start := time.Now()
	out := sim.run(10, false)
	require.True(t, out.exhausted)
	require.Equal(t, 1, out.backoffs)
	require.Less(t, time.Since(start), 2*singleAccountBackoffDelay, "no second 2 s wait")
	require.Equal(t, http.StatusServiceUnavailable, out.fs.LastFailoverErr.StatusCode)
	require.Equal(t, 1, relay.upstream.count())
}

// The refusal belongs to one response of one account: the next pool account
// answering a 403 without the header keeps its same-account retry.
func TestCarpoolFull_RefusalDoesNotCarryToNextAccount(t *testing.T) {
	sim := newCarpoolSim(t)
	first := sim.addUpstream(9001, http.StatusForbidden, noRetryFalse, true)
	second := sim.addUpstream(9003, http.StatusOK, nil, true)
	second.upstream.seq = []int{http.StatusForbidden}
	out := sim.run(10, false)
	require.Equal(t, int64(9003), out.successID)
	require.Equal(t, 1, first.upstream.count())
	require.Equal(t, 2, second.upstream.count(), "403 without the header, same-account retry, 200")
	require.Empty(t, out.rec.Header().Get("x-should-retry"))
}
