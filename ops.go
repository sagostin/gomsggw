package main

import (
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Message delivery status values stored in msg_records.status.
const (
	MsgStatusSent      = "sent"      // handed off to the destination (SMPP/MM4 session, webhook, or carrier API)
	MsgStatusDelivered = "delivered" // carrier confirmed delivery to the handset
	MsgStatusFailed    = "failed"    // gave up after retries, or the carrier reported a failure
	MsgStatusRejected  = "rejected"  // refused by the gateway before delivery was attempted (e.g. limits)
)

// Ops event levels and categories.
const (
	OpsLevelInfo  = "info"
	OpsLevelWarn  = "warn"
	OpsLevelError = "error"

	OpsCategoryMessage = "message"
	OpsCategorySession = "session"
	OpsCategoryCarrier = "carrier"
	OpsCategoryAdmin   = "admin" // changes made through the admin portal
)

const opsEventCapacity = 1000

// OpsEvent is a single operational event kept in memory for the admin portal.
type OpsEvent struct {
	ID       uint64    `json:"id"`
	Time     time.Time `json:"time"`
	Level    string    `json:"level"`
	Category string    `json:"category"`
	Message  string    `json:"message"`
	LogID    string    `json:"log_id,omitempty"`
	ClientID uint      `json:"client_id,omitempty"`
	Client   string    `json:"client,omitempty"`
	Carrier  string    `json:"carrier,omitempty"`
	Number   string    `json:"number,omitempty"`
	// Peer is the other party of a message event (Number is the side the
	// event is attributed to). ToClientID is the receiving client of a
	// client-to-client message, so either client's filter finds it.
	Peer       string `json:"peer,omitempty"`
	ToClientID uint   `json:"to_client_id,omitempty"`
	// Traffic marks a successful-message event: published to live viewers
	// but never stored, so routine traffic can't push failures out of the
	// in-memory history.
	Traffic bool `json:"traffic,omitempty"`
}

// CarrierHealth tracks recent outcomes for one carrier since the gateway started.
type CarrierHealth struct {
	Name           string     `json:"name"`
	Successes      uint64     `json:"successes"`
	Failures       uint64     `json:"failures"`
	LastSuccessAt  *time.Time `json:"last_success_at,omitempty"`
	LastFailureAt  *time.Time `json:"last_failure_at,omitempty"`
	LastError      string     `json:"last_error,omitempty"`
	LastInboundAt  *time.Time `json:"last_inbound_at,omitempty"`
	InboundCount   uint64     `json:"inbound_count"`
	LastCallbackAt *time.Time `json:"last_status_callback_at,omitempty"`
}

// OpsEventFilter narrows an Events query. Zero values match everything.
type OpsEventFilter struct {
	SinceID  uint64
	Level    string // exact level
	MinLevel string // "warn" matches warn and error
	Category string
	ClientID uint
	LogID    string
	Carrier  string
	Number   string // digits; matches Number or Peer containing them
	Query    string // case-insensitive text in message, client, number or log ID
	Limit    int
}

var opsLevelRank = map[string]int{OpsLevelInfo: 0, OpsLevelWarn: 1, OpsLevelError: 2}

func (f OpsEventFilter) matches(e OpsEvent) bool {
	if (f.Level != "" && e.Level != f.Level) ||
		(f.MinLevel != "" && opsLevelRank[e.Level] < opsLevelRank[f.MinLevel]) ||
		(f.Category != "" && e.Category != f.Category) ||
		(f.ClientID != 0 && e.ClientID != f.ClientID && e.ToClientID != f.ClientID) ||
		(f.LogID != "" && e.LogID != f.LogID) ||
		(f.Carrier != "" && e.Carrier != f.Carrier) {
		return false
	}
	if f.Number != "" {
		n, p := digitsOnly(e.Number), digitsOnly(e.Peer)
		if !(n != "" && strings.Contains(n, f.Number)) && !(p != "" && strings.Contains(p, f.Number)) {
			return false
		}
	}
	if f.Query != "" {
		q := strings.ToLower(f.Query)
		hay := strings.ToLower(e.Message + " " + e.Client + " " + e.Number + " " + e.Peer + " " + e.LogID + " " + e.Carrier)
		if !strings.Contains(hay, q) {
			return false
		}
	}
	return true
}

// OpsState holds live, in-memory operational state. All methods are safe on a
// nil receiver so code paths (and tests) without it keep working.
type OpsState struct {
	mu       sync.RWMutex
	events   []OpsEvent // ring buffer
	next     int
	full     bool
	seq      uint64
	subs     map[chan OpsEvent]struct{}
	carriers map[string]*CarrierHealth

	retrying  atomic.Int64
	StartedAt time.Time
}

func NewOpsState() *OpsState {
	return &OpsState{
		events:    make([]OpsEvent, opsEventCapacity),
		subs:      make(map[chan OpsEvent]struct{}),
		carriers:  make(map[string]*CarrierHealth),
		StartedAt: time.Now(),
	}
}

// AddEvent stores an event and fans it out to live subscribers (non-blocking).
func (o *OpsState) AddEvent(e OpsEvent) {
	if o == nil {
		return
	}
	o.mu.Lock()
	o.seq++
	e.ID = o.seq
	if e.Time.IsZero() {
		e.Time = time.Now()
	}
	o.events[o.next] = e
	o.next = (o.next + 1) % len(o.events)
	if o.next == 0 {
		o.full = true
	}
	for ch := range o.subs {
		select {
		case ch <- e:
		default: // slow subscriber: drop rather than block the router
		}
	}
	o.mu.Unlock()
}

// Events returns matching events, newest first.
func (o *OpsState) Events(f OpsEventFilter) []OpsEvent {
	if o == nil {
		return []OpsEvent{}
	}
	limit := f.Limit
	if limit <= 0 || limit > opsEventCapacity {
		limit = 100
	}
	o.mu.RLock()
	defer o.mu.RUnlock()

	count := o.next
	if o.full {
		count = len(o.events)
	}
	out := make([]OpsEvent, 0, limit)
	for i := 0; i < count && len(out) < limit; i++ {
		idx := (o.next - 1 - i + len(o.events)) % len(o.events)
		e := o.events[idx]
		if e.ID <= f.SinceID {
			break // older than the cursor; everything after is older still
		}
		if f.matches(e) {
			out = append(out, e)
		}
	}
	return out
}

// HasSubscribers reports whether anyone is watching the live feed.
func (o *OpsState) HasSubscribers() bool {
	if o == nil {
		return false
	}
	o.mu.RLock()
	defer o.mu.RUnlock()
	return len(o.subs) > 0
}

// Publish sends an event to live subscribers without storing it.
func (o *OpsState) Publish(e OpsEvent) {
	if o == nil {
		return
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	if len(o.subs) == 0 {
		return
	}
	o.seq++
	e.ID = o.seq
	if e.Time.IsZero() {
		e.Time = time.Now()
	}
	for ch := range o.subs {
		select {
		case ch <- e:
		default:
		}
	}
}

// Subscribe returns a channel of new events. Call the returned func to stop.
func (o *OpsState) Subscribe() (<-chan OpsEvent, func()) {
	ch := make(chan OpsEvent, 64)
	if o == nil {
		return ch, func() {}
	}
	o.mu.Lock()
	o.subs[ch] = struct{}{}
	o.mu.Unlock()
	return ch, func() {
		o.mu.Lock()
		delete(o.subs, ch)
		o.mu.Unlock()
	}
}

func (o *OpsState) carrier(name string) *CarrierHealth {
	h, ok := o.carriers[name]
	if !ok {
		h = &CarrierHealth{Name: name}
		o.carriers[name] = h
	}
	return h
}

// CarrierSuccess records a successful outbound send through a carrier.
func (o *OpsState) CarrierSuccess(name string) {
	if o == nil || name == "" {
		return
	}
	now := time.Now()
	o.mu.Lock()
	h := o.carrier(name)
	h.Successes++
	h.LastSuccessAt = &now
	o.mu.Unlock()
}

// CarrierFailure records a failed outbound send through a carrier.
func (o *OpsState) CarrierFailure(name string, err error) {
	if o == nil || name == "" {
		return
	}
	now := time.Now()
	o.mu.Lock()
	h := o.carrier(name)
	h.Failures++
	h.LastFailureAt = &now
	if err != nil {
		h.LastError = err.Error()
	}
	o.mu.Unlock()
}

// CarrierInbound records a webhook received from a carrier.
func (o *OpsState) CarrierInbound(name string) {
	if o == nil || name == "" {
		return
	}
	now := time.Now()
	o.mu.Lock()
	h := o.carrier(name)
	h.InboundCount++
	h.LastInboundAt = &now
	o.mu.Unlock()
}

// CarrierStatusCallback records a delivery status report received from a carrier.
func (o *OpsState) CarrierStatusCallback(name string) {
	if o == nil || name == "" {
		return
	}
	now := time.Now()
	o.mu.Lock()
	o.carrier(name).LastCallbackAt = &now
	o.mu.Unlock()
}

// CarrierSnapshot returns a copy of every tracked carrier's health, sorted by name.
func (o *OpsState) CarrierSnapshot() []CarrierHealth {
	if o == nil {
		return []CarrierHealth{}
	}
	o.mu.RLock()
	out := make([]CarrierHealth, 0, len(o.carriers))
	for _, h := range o.carriers {
		out = append(out, *h)
	}
	o.mu.RUnlock()
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// RetryStarted/RetryDone track messages currently waiting in a retry delay.
func (o *OpsState) RetryStarted() {
	if o != nil {
		o.retrying.Add(1)
	}
}

func (o *OpsState) RetryDone() {
	if o != nil {
		o.retrying.Add(-1)
	}
}

// Retrying returns how many messages are currently waiting to be retried.
func (o *OpsState) Retrying() int64 {
	if o == nil {
		return 0
	}
	return o.retrying.Load()
}
