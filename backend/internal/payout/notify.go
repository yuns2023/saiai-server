package payout

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"strings"
	"sync"
	"time"
)

// Notification kinds. Event kinds (queued, paid, refunded) are sent once
// per request; alert kinds at most once per hour per (kind, scope).
const (
	NoticeQueued   = "queued"
	NoticePaid     = "paid"
	NoticeRefunded = "refunded"
	AlertReview    = "review"
	AlertStuck     = "stuck"
	AlertLowFunds  = "low_funds"
	// AlertShortfall: a queued request is larger than the hot wallet's
	// balance (scope = network/asset/#id).
	AlertShortfall = "shortfall"
	AlertDisabled  = "chain_disabled"
	AlertFrozen    = "chain_frozen"
	AlertError     = "payer_error"
)

// AlertInterval is the dedupe window of alerts.
const AlertInterval = time.Hour

// Sender delivers one text message.
type Sender interface {
	Send(ctx context.Context, text string) error
}

// Notifier dedupes and sends. Send failures are logged and never change
// any request state.
type Notifier struct {
	sender Sender
	logf   func(format string, args ...any)
	now    func() time.Time

	mu   sync.Mutex
	last map[string]time.Time
	once map[string]bool

	// queue: set by StartAsync; alerts and events are then sent from a
	// bounded queue by one background sender, so a slow or failing channel
	// never holds up a payout round. pending counts queued + in-progress.
	queue   chan string
	pending sync.WaitGroup
}

// StartAsync makes Alert and Event non-blocking: they enqueue (up to size
// messages) and one goroutine sends them in order, each send bounded by
// 15 s. A message that does not fit is dropped and its dedupe entry
// forgotten, so the next occurrence is sent. Deliver stays synchronous
// (its callers keep their own durable record). Call it once, before use.
func (n *Notifier) StartAsync(size int) {
	if n.sender == nil || n.queue != nil {
		return
	}
	if size <= 0 {
		size = 256
	}
	n.queue = make(chan string, size)
	go func() {
		for text := range n.queue {
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			if err := n.sender.Send(ctx, text); err != nil {
				n.logf("notify: send failed: %v", err)
			}
			cancel()
			n.pending.Done()
		}
	}()
}

// Flush waits until every queued message was sent (or failed), at most d.
// It reports whether the queue drained.
func (n *Notifier) Flush(d time.Duration) bool {
	done := make(chan struct{})
	go func() {
		n.pending.Wait()
		close(done)
	}()
	select {
	case <-done:
		return true
	case <-time.After(d):
		return false
	}
}

// NewNotifier wraps a sender (nil = log only).
func NewNotifier(sender Sender, logf func(string, ...any)) *Notifier {
	if logf == nil {
		logf = func(string, ...any) {}
	}
	return &Notifier{sender: sender, logf: logf, now: time.Now, last: map[string]time.Time{}, once: map[string]bool{}}
}

// Event sends a per-request event once (per process).
func (n *Notifier) Event(ctx context.Context, kind string, requestID int64, text string) {
	k := fmt.Sprintf("%s/%d", kind, requestID)
	n.mu.Lock()
	if n.once[k] {
		n.mu.Unlock()
		return
	}
	n.once[k] = true
	n.mu.Unlock()
	n.send(ctx, text, func() { n.mu.Lock(); delete(n.once, k); n.mu.Unlock() })
}

// Alert sends at most once per AlertInterval per (kind, network scope).
func (n *Notifier) Alert(ctx context.Context, kind, scope, text string) {
	k := kind + "/" + scope
	n.logf("alert %s/%s: %s", kind, scope, text)
	n.mu.Lock()
	if t, ok := n.last[k]; ok && n.now().Sub(t) < AlertInterval {
		n.mu.Unlock()
		return
	}
	n.last[k] = n.now()
	n.mu.Unlock()
	n.send(ctx, text, func() { n.mu.Lock(); delete(n.last, k); n.mu.Unlock() })
}

// send delivers now, or enqueues after StartAsync (forget runs when the
// queue is full and the message is dropped).
func (n *Notifier) send(ctx context.Context, text string, forget func()) {
	if n.queue == nil {
		if err := n.Deliver(ctx, text); err != nil && !errors.Is(err, ErrNoSender) {
			n.logf("notify: send failed: %v", err)
		}
		return
	}
	n.logf("notify: %s", text)
	n.pending.Add(1)
	select {
	case n.queue <- text:
	default:
		n.pending.Done()
		forget()
		n.logf("notify: queue full; message dropped (sent again on its next occurrence)")
	}
}

// ErrNoSender: no channel is configured; the message was only logged.
var ErrNoSender = errors.New("notify: no sender configured (logged only)")

// Deliver sends one message now, without dedupe, and reports the send
// error (the caller keeps its own durable record). Without a sender the
// message is only logged and ErrNoSender is returned (not delivered).
func (n *Notifier) Deliver(ctx context.Context, text string) error {
	n.logf("notify: %s", text)
	if n.sender == nil {
		return ErrNoSender
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	return n.sender.Send(ctx, text)
}

// ShortAddress renders head…tail of an address.
func ShortAddress(a string) string {
	if len(a) <= 12 {
		return a
	}
	return a[:6] + "…" + a[len(a)-4:]
}

// FormatUnits renders integer units of a coin with the given decimals,
// truncated (never rounded up) to shown fraction digits: 49_999_999 with
// decimals 6, shown 2 → "49.99".
func FormatUnits(v *big.Int, decimals, shown int) string {
	if v == nil {
		return "?"
	}
	shown = max(0, min(shown, decimals))
	a := new(big.Int).Abs(v)
	a.Quo(a, new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(decimals-shown)), nil))
	s := a.String()
	if shown > 0 {
		if len(s) <= shown {
			s = strings.Repeat("0", shown-len(s)+1) + s
		}
		s = s[:len(s)-shown] + "." + s[len(s)-shown:]
	}
	if v.Sign() < 0 {
		s = "-" + s
	}
	return s
}

// FormatCents renders cents as dollars.
func FormatCents(c int64) string { return fmt.Sprintf("%d.%02d", c/100, c%100) }

// RequestLine is the common request description of a message: id,
// network, asset, amount and the address head…tail only.
func RequestLine(id int64, network, asset string, cents int64, address string) string {
	return fmt.Sprintf("#%d %s %s %s → %s", id, network, asset, FormatCents(cents), ShortAddress(address))
}

// TelegramSender posts to the Telegram Bot API. The token is part of the
// URL path, so errors never include the URL or the response body.
type TelegramSender struct {
	token  string
	chatID string
	client *http.Client
	base   string
}

// NewTelegramSender builds a sender; base "" = https://api.telegram.org.
func NewTelegramSender(token, chatID string, client *http.Client, base string) *TelegramSender {
	if client == nil {
		// Never follow redirects: the token is in the URL path.
		client = &http.Client{Timeout: 15 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		}}
	}
	if base == "" {
		base = "https://api.telegram.org"
	}
	return &TelegramSender{token: strings.TrimSpace(token), chatID: strings.TrimSpace(chatID), client: client, base: strings.TrimRight(base, "/")}
}

// Send implements Sender.
func (t *TelegramSender) Send(ctx context.Context, text string) error {
	body, _ := json.Marshal(map[string]any{"chat_id": t.chatID, "text": text, "disable_web_page_preview": true})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, t.base+"/bot"+t.token+"/sendMessage", bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("telegram: build request failed")
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := t.client.Do(req)
	if err != nil {
		return fmt.Errorf("telegram: request failed")
	}
	defer func() { _ = resp.Body.Close() }()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("telegram: http %d", resp.StatusCode)
	}
	return nil
}
