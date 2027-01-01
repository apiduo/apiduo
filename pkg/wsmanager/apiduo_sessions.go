package wsmanager

import (
	"context"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
)

// 渠道关闭会立即移除路由登记。进程关停另等到整个 handler 和它的计费工作结束。
type ChargeOutcome struct {
	Funding, Token           string
	FundingFlush, TokenFlush string
}
type SessionInfo struct {
	FundingFlush, TokenFlush                                       string
	Phase                                                          string
	FundingAttempt, TokenAttempt, FundingConfirmed, TokenConfirmed int
	Compensation                                                   string
	Attempted                                                      int
	Kind, RequestID, Source                                        string
	TokenID, SubscriptionID                                        int
	UserID, ChannelID, Charged                                     int
	Started                                                        int64
	Pending                                                        bool
	Expected, Prepaid, InputTokens, OutputTokens                   int
	Funding, Token, LogState                                       string
	uncertain, reported                                            bool
}
type SessionGroup struct {
	mu      sync.Mutex
	closed  bool
	active  map[*Session]struct{}
	drained chan struct{}
}
type Session struct {
	group    *SessionGroup
	info     SessionInfo
	close    func()
	requests map[string]*SessionInfo
	reported bool
}
type sessionKey struct{}

var Gateway = NewSessionGroup()

func NewSessionGroup() *SessionGroup {
	return &SessionGroup{active: make(map[*Session]struct{}), drained: make(chan struct{})}
}

func (g *SessionGroup) Open(ctx context.Context, info SessionInfo, close func()) (context.Context, *Session) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.closed {
		return ctx, nil
	}
	if info.RequestID == "" {
		info.RequestID = common.NewRequestId()
	}
	info.Started = time.Now().Unix()
	s := &Session{group: g, info: info, close: close, requests: make(map[string]*SessionInfo)}
	g.active[s] = struct{}{}
	return context.WithValue(ctx, sessionKey{}, s), s
}

func FromContext(ctx context.Context) *Session {
	s, _ := ctx.Value(sessionKey{}).(*Session)
	return s
}

// 连接上多个 response.create 各自承担结算和日志义务。空 ID 只用于连接级的 Realtime 调用。
func (s *Session) requestLocked(id string) *SessionInfo {
	if id == "" {
		id = s.info.RequestID
	}
	if row := s.requests[id]; row != nil {
		return row
	}
	row := s.info
	row.RequestID = id
	row.Started = time.Now().Unix()
	row.Pending = true
	row.Funding, row.Token, row.LogState = "pending", "not_attempted", "pending"
	s.requests[id] = &row
	return &row
}

// 单次预扣完成后登记，避免另一笔未决请求掩盖正在等待上游响应的预扣。
// 补扣与原预扣分别留痕。只有两个账户的结果都明确时才能重新允许退款。
func (s *Session) Supplement(id string, amount, held, tokenHeld int, funding, token, compensation string, uncertain bool) {
	s.group.mu.Lock()
	defer s.group.mu.Unlock()
	row := s.requestLocked(id)
	if row.uncertain {
		return
	}
	row.SetSupplement(amount, held, tokenHeld, funding, token, compensation, uncertain)
}

func (row *SessionInfo) SetSupplement(amount, held, tokenHeld int, funding, token, compensation string, uncertain bool) {
	row.Phase, row.Attempted, row.Prepaid = "supplement", amount, held
	row.FundingAttempt, row.TokenAttempt = amount, 0
	row.FundingConfirmed, row.TokenConfirmed = held, tokenHeld
	if token != "not_attempted" {
		row.TokenAttempt = amount
	}
	if funding == "confirmed" && compensation != "confirmed" {
		row.FundingConfirmed += amount
	}
	if token == "confirmed" {
		row.TokenConfirmed += amount
	}
	row.Funding, row.Token, row.Compensation = funding, token, compensation
	row.uncertain = uncertain
}

func (s *Session) Reserved(id string, user, token, subscription, prepaid int, source string) {
	s.group.mu.Lock()
	defer s.group.mu.Unlock()
	row := s.requestLocked(id)
	row.UserID, row.TokenID, row.SubscriptionID, row.Prepaid, row.Source = user, token, subscription, prepaid, source
}

// 预扣的两个账户分开记录。尚未执行的写入不与提交未知混淆。
func (s *Session) ReservationStep(id, funding, token string, amount int, uncertain bool) {
	s.group.mu.Lock()
	defer s.group.mu.Unlock()
	r := s.requestLocked(id)
	if r.uncertain {
		return
	}
	r.Phase, r.Attempted = "reservation", amount
	r.Funding, r.Token, r.uncertain = funding, token, uncertain
}

func (s *Session) ReservationRejected(id string) {
	s.group.mu.Lock()
	defer s.group.mu.Unlock()
	if id == "" {
		id = s.info.RequestID
	}
	if r := s.requests[id]; r != nil && !r.uncertain && r.Phase == "reservation" {
		delete(s.requests, id)
	}
}

func (s *Session) Attempt(id, phase string, amount int) {
	s.group.mu.Lock()
	defer s.group.mu.Unlock()
	r := s.requestLocked(id)
	if !r.uncertain {
		r.Phase, r.Attempted = phase, amount
	}
}

// 在单笔请求交还控制权之前交接证据。Finish 和 Shutdown 复用 reported 去重。
func (s *Session) ReportRequest(id string, report func(SessionInfo)) {
	s.group.mu.Lock()
	defer s.group.mu.Unlock()
	if id == "" {
		id = s.info.RequestID
	}
	if row := s.requests[id]; row != nil && !row.reported {
		report(*row)
		row.reported = true
	}
}

func (s *Session) Refunded(id string) {
	s.group.mu.Lock()
	defer s.group.mu.Unlock()
	if id == "" {
		id = s.info.RequestID
	}
	if row := s.requests[id]; row != nil && !row.uncertain && row.Charged == 0 && (row.Funding == "pending" || row.Phase == "supplement" || row.Phase == "refund") {
		delete(s.requests, id)
	}
}

func (s *Session) Charge(request string, user, channel, quota int) {
	s.group.mu.Lock()
	defer s.group.mu.Unlock()
	row := s.requestLocked(request)
	row.UserID, row.ChannelID = user, channel
	row.Charged += quota
}

func (s *Session) Observe(id string, expected, prepaid, input, output int) {
	s.group.mu.Lock()
	defer s.group.mu.Unlock()
	row := s.requestLocked(id)
	row.Expected, row.Prepaid = expected, prepaid
	if input >= 0 {
		row.InputTokens, row.OutputTokens = input, output
	}
}

func (s *Session) Charged(id string) int {
	s.group.mu.Lock()
	defer s.group.mu.Unlock()
	if id == "" {
		id = s.info.RequestID
	}
	if row := s.requests[id]; row != nil {
		return row.Charged
	}
	return 0
}

// 资金成功而 Token 失败时仍应记消费日志，但日志成功不能替代 Token 确认。
func (s *Session) Result(id string, funding bool, err error) {
	s.group.mu.Lock()
	defer s.group.mu.Unlock()
	row := s.requestLocked(id)
	if row.uncertain {
		return
	}
	if err == nil {
		row.Funding, row.Token = "confirmed", "confirmed"
		return
	}
	row.uncertain = true
	row.Funding, row.Token = "unknown", "not_attempted"
	if funding {
		row.Funding, row.Token = "confirmed", "unknown"
	}
}

func (row *SessionInfo) SetOutcome(out ChargeOutcome) {
	row.Funding, row.Token = out.Funding, out.Token
	row.FundingFlush, row.TokenFlush = out.FundingFlush, out.TokenFlush
	row.FundingAttempt = row.Attempted
	row.TokenAttempt, row.FundingConfirmed, row.TokenConfirmed = 0, 0, 0
	if out.Token != "not_attempted" {
		row.TokenAttempt = row.Attempted
	}
	if out.Funding == "confirmed" {
		row.FundingConfirmed = row.Attempted
	}
	if out.Token == "confirmed" {
		row.TokenConfirmed = row.Attempted
	}
}

func (s *Session) RecordOutcome(id string, out ChargeOutcome, err error) {
	s.group.mu.Lock()
	defer s.group.mu.Unlock()
	row := s.requestLocked(id)
	if row.uncertain {
		return
	}
	row.SetOutcome(out)
	row.uncertain = err != nil
}

func (s *Session) Uncertain(ids ...string) {
	s.group.mu.Lock()
	defer s.group.mu.Unlock()
	id := ""
	if len(ids) > 0 {
		id = ids[0]
	}
	row := s.requestLocked(id)
	if row.uncertain {
		return
	}
	row.uncertain = true
	row.Funding, row.Token = "unknown", "unknown"
}

func (s *Session) IsUncertain(id string) bool {
	s.group.mu.Lock()
	defer s.group.mu.Unlock()
	if id == "" {
		id = s.info.RequestID
	}
	row := s.requests[id]
	return row != nil && row.uncertain
}

func (s *Session) Logged(ids ...string) {
	id := ""
	if len(ids) > 0 {
		id = ids[0]
	}
	s.LogResult(id, "delivered")
}

func (s *Session) LogResult(id, state string) {
	s.group.mu.Lock()
	defer s.group.mu.Unlock()
	if id == "" {
		id = s.info.RequestID
	}
	row := s.requests[id]
	if row == nil {
		return
	}
	row.LogState = state
	if !row.uncertain && row.Funding == "confirmed" && row.Token == "confirmed" && (state == "delivered" || state == "disabled" || state == "no_usage") {
		delete(s.requests, id)
	}
}

func (s *Session) outstandingLocked(timeout bool) []SessionInfo {
	var pending []SessionInfo
	for _, row := range s.requests {
		if !row.reported {
			row.reported = true
			pending = append(pending, *row)
		}
	}
	if timeout && len(s.requests) == 0 && !s.reported {
		s.reported = true
		pending = append(pending, s.info)
	}
	return pending
}

func (s *Session) Finish(onPending func(SessionInfo)) {
	g := s.group
	g.mu.Lock()
	defer g.mu.Unlock()
	if _, ok := g.active[s]; !ok {
		return
	}
	for _, row := range s.outstandingLocked(false) {
		onPending(row)
	}
	delete(g.active, s)
	if g.closed && len(g.active) == 0 {
		close(g.drained)
	}
}

func (g *SessionGroup) Shutdown(ctx context.Context) []SessionInfo {
	g.mu.Lock()
	if !g.closed {
		g.closed = true
		if len(g.active) == 0 {
			close(g.drained)
		}
		for s := range g.active {
			go s.close()
		}
	}
	g.mu.Unlock()
	select {
	case <-g.drained:
		return nil
	case <-ctx.Done():
		g.mu.Lock()
		defer g.mu.Unlock()
		pending := make([]SessionInfo, 0, len(g.active))
		for s := range g.active {
			pending = append(pending, s.outstandingLocked(true)...)
		}
		return pending
	}
}

// ReservationStepDual records reservation step with explicit per-leg attempt amounts.
func (s *Session) ReservationStepDual(id, funding, token string, fundingAttempt, tokenAttempt int, uncertain bool) {
	s.group.mu.Lock()
	defer s.group.mu.Unlock()
	r := s.requestLocked(id)
	if r.uncertain {
		return
	}
	r.Phase, r.Attempted = "reservation", fundingAttempt
	r.Funding, r.Token, r.uncertain = funding, token, uncertain
	r.FundingAttempt, r.TokenAttempt = fundingAttempt, tokenAttempt
}

// RefundAttemptDual records refund phase with independent funding/token amounts.
func (s *Session) RefundAttemptDual(id string, fundingAttempt, tokenAttempt int) {
	s.group.mu.Lock()
	defer s.group.mu.Unlock()
	r := s.requestLocked(id)
	if !r.uncertain {
		r.Phase = "refund"
		r.Attempted = fundingAttempt
		r.FundingAttempt, r.TokenAttempt = fundingAttempt, tokenAttempt
	}
}

// ApplyDualLegs applies explicit per-leg delta amounts after SetOutcome without
// changing Funding/Token states or flush outcomes computed by confirmCharge.
func (row *SessionInfo) ApplyDualLegs(out ChargeOutcome, fundingAttempt, tokenAttempt int, tokenAttempted bool) {
	row.SetOutcome(out)
	row.FundingAttempt = fundingAttempt
	row.TokenAttempt = tokenAttempt
	if !tokenAttempted {
		row.TokenAttempt = 0
	}
	row.FundingConfirmed, row.TokenConfirmed = 0, 0
	if out.Funding == "confirmed" {
		row.FundingConfirmed = fundingAttempt
	}
	if out.Token == "confirmed" {
		row.TokenConfirmed = row.TokenAttempt
	}
}

// RecordOutcomeDual records outcome under group lock using per-account attempt amounts.
func (s *Session) RecordOutcomeDual(id string, out ChargeOutcome, err error, fundingAttempt, tokenAttempt int, tokenAttempted bool) {
	s.group.mu.Lock()
	defer s.group.mu.Unlock()
	row := s.requestLocked(id)
	if row.uncertain {
		return
	}
	row.ApplyDualLegs(out, fundingAttempt, tokenAttempt, tokenAttempted)
	row.uncertain = err != nil
}

// SupplementDual mirrors Supplement with independent funding/token deltas.
func (s *Session) SupplementDual(id string, fundingDelta, tokenDelta, held, tokenHeld int, funding, token, compensation string, uncertain bool) {
	s.group.mu.Lock()
	defer s.group.mu.Unlock()
	row := s.requestLocked(id)
	if row.uncertain {
		return
	}
	row.SetSupplement(fundingDelta, held, tokenHeld, funding, token, compensation, uncertain)
	row.TokenAttempt = 0
	if token != "not_attempted" {
		row.TokenAttempt = tokenDelta
	}
	if token == "confirmed" {
		row.TokenConfirmed = tokenHeld + tokenDelta
	}
}
