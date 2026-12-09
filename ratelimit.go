package kioom

import (
	"context"
	"fmt"
	"sync"
	"time"
)

// quoteChartReducedTRs lists the 국내주식 시세/차트 TRs whose server-side
// 유량제어 was temporarily reduced from 5 req/s to 3 req/s per the Kiwoom
// notice 「국내주식 시세/차트 TR 유량제어 일시 감축 안내」 (2026-12-09; 적용:
// 2026-12-09 18시~22시 이후). The notice states the 원복 시점 will be
// announced separately — drop this group once Kiwoom restores 5 req/s.
// Only TRs implemented by this package are listed; the notice's full 대상
// TR list also includes TRs go_kioom does not wrap (정규장 차트 ka11079~ka11094,
// 업종 차트 ka20004~ka20019, 금현물 ka50010~ka50101, 프로그램매매 ka90005~ka90013).
var quoteChartReducedTRs = []string{
	// 시세 (/api/dostk/mrkcond, generated APIs)
	"ka10004", // 주식호가요청
	"ka10005", // 주식일주월시분요청
	"ka10006", // 주식시분요청
	"ka10007", // 시세표성정보요청
	"ka10011", // 신주인수권전체시세요청
	"ka10044", // 일별기관매매종목요청
	"ka10045", // 종목별기관매매추이요청
	"ka10046", // 체결강도추이시간별요청
	"ka10047", // 체결강도추이일별요청
	"ka10063", // 장중투자자별매매요청
	"ka10066", // 장마감후투자자별매매요청
	"ka10078", // 증권사별종목매매동향요청
	"ka10086", // 일별주가요청
	// 차트 (/api/dostk/chart)
	"ka10060",           // 종목별투자자기관별차트요청
	"ka10064",           // 장중투자자별매매차트요청
	API_GetTickChart,    // ka10079 주식틱차트조회요청
	API_GetMinuteChart,  // ka10080 주식분봉차트조회요청
	API_GetDailyChart,   // ka10081 주식일봉차트조회요청
	API_GetWeeklyChart,  // ka10082 주식주봉차트조회요청
	API_GetMonthlyChart, // ka10083 주식월봉차트조회요청
	API_GetYearlyChart,  // ka10094 주식년봉차트조회요청
}

// defaultRateLimits holds the per-TR request rates Kiwoom publishes, in
// requests per second, for endpoints whose limit is tighter than the general
// allowance. The client spaces calls to these TRs evenly so a loop or a burst
// of goroutines cannot trip the server-side 유량제어 (rate limit).
//
// Kiwoom tightened kt00018 (계좌평가잔고내역요청) from 5 req/s to 3 req/s
// effective 2026-10-29 18:00 KST.
var defaultRateLimits = func() map[string]int {
	limits := map[string]int{
		API_GetAccountBalance: 3,
	}
	for _, apiID := range quoteChartReducedTRs {
		limits[apiID] = 3
	}
	return limits
}()

// rateLimiter spaces calls so that at most one request starts per interval.
type rateLimiter struct {
	mu       sync.Mutex
	interval time.Duration
	next     time.Time
}

func newRateLimiter(perSecond int) *rateLimiter {
	return &rateLimiter{interval: time.Second / time.Duration(perSecond)}
}

// wait blocks until the next request slot is available or ctx is done.
func (l *rateLimiter) wait(ctx context.Context) error {
	l.mu.Lock()
	now := time.Now()
	if l.next.Before(now) {
		l.next = now
	}
	delay := l.next.Sub(now)
	l.next = l.next.Add(l.interval)
	l.mu.Unlock()

	if delay <= 0 {
		return nil
	}

	timer := time.NewTimer(delay)
	defer timer.Stop()

	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// WithRateLimit overrides the client-side request rate for a TR code.
// perSecond is the maximum number of requests per second; values <= 0 disable
// throttling for that TR and leave the limit to the server.
func WithRateLimit(apiID string, perSecond int) Option {
	return func(c *Client) {
		c.rateLimits[apiID] = perSecond
	}
}

// WithoutRateLimit disables all client-side throttling. Use it only when the
// caller already paces requests itself; Kiwoom rejects calls above its limits.
func WithoutRateLimit() Option {
	return func(c *Client) {
		c.rateLimitDisabled = true
	}
}

// waitRateLimit blocks until a request for apiID is allowed by the client-side
// rate limit.
func (c *Client) waitRateLimit(ctx context.Context, apiID string) error {
	if apiID == "" || c.rateLimitDisabled {
		return nil
	}
	perSecond, ok := c.rateLimits[apiID]
	if !ok || perSecond <= 0 {
		return nil
	}

	c.rateMu.Lock()
	limiter, ok := c.rateLimiters[apiID]
	if !ok {
		limiter = newRateLimiter(perSecond)
		c.rateLimiters[apiID] = limiter
	}
	c.rateMu.Unlock()

	if err := limiter.wait(ctx); err != nil {
		return fmt.Errorf("rate limit wait for %s: %w", apiID, err)
	}
	return nil
}
