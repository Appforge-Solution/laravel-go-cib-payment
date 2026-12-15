package cib

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
)

// Operation determines how Hosted Checkout handles the payment.
type Operation string

const (
	// Purchase authorizes and captures funds in one step.
	Purchase Operation = "PURCHASE"
	// Authorize reserves funds for later capture.
	Authorize Operation = "AUTHORIZE"
)

// Checkout describes a Hosted Checkout session. Amount is in major units:
// whole forints for HUF (14900) or at most two decimals for EUR and USD (19.95).
type Checkout struct {
	OrderID      string
	Amount       float64
	Currency     string
	MerchantName string
	ReturnURL    string
	Operation    Operation
	MerchantURL  string
	CancelURL    string
	TimeoutURL   string
	Locale       string
	Description  string
	Reference    string
}

// Session holds the checkout parameters. Store SuccessIndicator server-side for [VerifyReturn].
type Session struct{ SessionID, SessionVersion, SuccessIndicator, CheckoutMode, CheckoutScriptURL string }

// String formats the session ID and redacts the success indicator.
func (s Session) String() string {
	return "Session{SessionID:" + s.SessionID + ", SuccessIndicator:[redacted]}"
}

// GoString redacts the success indicator in Go-syntax output.
func (s Session) GoString() string { return s.String() }

// InitiateCheckout starts a hosted session. The default operation is Purchase.
func (c *Client) InitiateCheckout(ctx context.Context, in Checkout) (Session, error) {
	amount, err := FormatAmount(in.Amount, in.Currency)
	if in.Operation == "" {
		in.Operation = Purchase
	}
	if err != nil || !validID(in.OrderID) || strings.TrimSpace(in.MerchantName) == "" || in.ReturnURL == "" || (in.Operation != Purchase && in.Operation != Authorize) {
		return Session{}, ErrInvalid
	}
	for _, s := range []string{in.ReturnURL, in.MerchantURL, in.CancelURL, in.TimeoutURL} {
		if s != "" {
			u, err := url.Parse(s)
			if err != nil || u.Hostname() == "" || u.User != nil || (u.Scheme != "https" && u.Scheme != "http") {
				return Session{}, ErrInvalid
			}
		}
	}
	merchant := map[string]string{"name": in.MerchantName}
	if in.MerchantURL != "" {
		merchant["url"] = in.MerchantURL
	}
	interaction := map[string]any{"operation": in.Operation, "merchant": merchant, "returnUrl": in.ReturnURL}
	for k, v := range map[string]string{"cancelUrl": in.CancelURL, "timeoutUrl": in.TimeoutURL, "locale": in.Locale} {
		if v != "" {
			interaction[k] = v
		}
	}
	order := map[string]string{"id": in.OrderID, "amount": amount, "currency": in.Currency}
	if in.Description != "" {
		order["description"] = in.Description
	}
	if in.Reference != "" {
		order["reference"] = in.Reference
	}
	var out struct {
		Session                                struct{ ID, Version string }
		SuccessIndicator, CheckoutMode, Result string
	}
	if err := c.request(ctx, "POST", []string{"session"}, map[string]any{"apiOperation": "INITIATE_CHECKOUT", "interaction": interaction, "order": order}, &out); err != nil {
		return Session{}, err
	}
	if out.Session.ID == "" || out.SuccessIndicator == "" || (out.Result != "" && out.Result != "SUCCESS") {
		return Session{}, ErrResponse
	}
	return Session{out.Session.ID, out.Session.Version, out.SuccessIndicator, out.CheckoutMode, c.CheckoutScriptURL()}, nil
}

// VerifyReturn checks the redirect. Retrieve the order before fulfillment.
func VerifyReturn(stored, resultIndicator string) bool {
	return stored != "" && subtle.ConstantTimeCompare([]byte(stored), []byte(resultIndicator)) == 1
}

// Status describes the gateway's current order state.
type Status string

const (
	// Captured means the full payment was captured.
	Captured Status = "CAPTURED"
	// Authorized means funds were reserved for capture.
	Authorized Status = "AUTHORIZED"
	// PartiallyCaptured means only part of the authorization was captured.
	PartiallyCaptured Status = "PARTIALLY_CAPTURED"
	// Refunded means the full captured amount was refunded.
	Refunded Status = "REFUNDED"
	// PartiallyRefunded means part of the captured amount was refunded.
	PartiallyRefunded Status = "PARTIALLY_REFUNDED"
	// Cancelled means the order was cancelled.
	Cancelled Status = "CANCELLED"
	// Failed means the gateway reported an unsuccessful order.
	Failed Status = "FAILED"
	// Initiated means payment was initiated.
	Initiated Status = "INITIATED"
)

// Order contains the order state, monetary totals and transaction history.
type Order struct {
	ID                    string
	Status                Status
	Amount                json.Number
	TotalAuthorizedAmount json.Number
	TotalCapturedAmount   json.Number
	TotalRefundedAmount   json.Number
	Currency              string
	Transactions          []TransactionResult `json:"transaction"`
}

// Transaction identifies one operation, its amount and any targeted transaction.
type Transaction struct {
	ID, Type, Currency, Reference, TargetTransactionID string
	Amount                                             json.Number
}

// TransactionResult pairs the gateway outcome with the transaction and order details.
type TransactionResult struct {
	Result      string
	Order       Order
	Transaction Transaction
	Response    struct{ GatewayCode string }
}

var responseDecimalPattern = regexp.MustCompile("^[0-9]+([.][0-9]+)?$")

func validResponseNumber(n json.Number) bool {
	return n == "" || responseDecimalPattern.MatchString(n.String())
}

func validOrderAmounts(o Order) bool {
	if !validResponseNumber(o.Amount) || !validResponseNumber(o.TotalAuthorizedAmount) ||
		!validResponseNumber(o.TotalCapturedAmount) || !validResponseNumber(o.TotalRefundedAmount) {
		return false
	}
	for _, tx := range o.Transactions {
		if !validResponseNumber(tx.Transaction.Amount) {
			return false
		}
	}
	return true
}

// RetrieveOrder fetches an order by merchant order ID for reconciliation.
func (c *Client) RetrieveOrder(ctx context.Context, id string) (Order, error) {
	var out Order
	err := c.request(ctx, "GET", []string{"order", id}, nil, &out)
	if err != nil {
		return Order{}, err
	}
	if out.ID != id || out.Amount == "" || out.Currency == "" || !validOrderAmounts(out) {
		return Order{}, ErrResponse
	}
	return out, nil
}

func (c *Client) transact(ctx context.Context, id, tx, op string, fields map[string]string) (TransactionResult, error) {
	method := "GET"
	var payload any
	if op != "" {
		method = "PUT"
		payload = map[string]any{"apiOperation": op, "transaction": fields}
	}
	var out TransactionResult
	err := c.request(ctx, method, []string{"order", id, "transaction", tx}, payload, &out)
	if err != nil {
		return TransactionResult{}, err
	}
	if out.Transaction.ID != tx || out.Result == "" || (out.Order.ID != "" && out.Order.ID != id) ||
		!validResponseNumber(out.Transaction.Amount) || !validOrderAmounts(out.Order) {
		return TransactionResult{}, ErrResponse
	}
	return out, nil
}

// RetrieveTransaction looks up transaction tx within order id.
func (c *Client) RetrieveTransaction(ctx context.Context, id, tx string) (TransactionResult, error) {
	return c.transact(ctx, id, tx, "", nil)
}

// Payment is a capture or refund amount in major units, e.g. 14900 HUF or 9.95 EUR.
type Payment struct {
	Amount              float64
	Currency, Reference string
}

func (c *Client) pay(ctx context.Context, id, tx, op string, p Payment, target string) (TransactionResult, error) {
	amount, e := FormatAmount(p.Amount, p.Currency)
	if e != nil {
		return TransactionResult{}, e
	}
	fields := map[string]string{"amount": amount, "currency": p.Currency}
	if p.Reference != "" {
		fields["reference"] = p.Reference
	}
	if target != "" {
		if !validID(target) {
			return TransactionResult{}, ErrInvalid
		}
		fields["targetTransactionId"] = target
	}
	return c.transact(ctx, id, tx, op, fields)
}

// Capture collects funds against a prior authorization using a new transaction ID.
func (c *Client) Capture(ctx context.Context, id, tx string, p Payment) (TransactionResult, error) {
	return c.pay(ctx, id, tx, "CAPTURE", p, "")
}

// Refund accepts an empty target when the gateway should select the original transaction.
func (c *Client) Refund(ctx context.Context, id, tx string, p Payment, target string) (TransactionResult, error) {
	return c.pay(ctx, id, tx, "REFUND", p, target)
}

// Void creates a separate transaction targeting an eligible earlier transaction.
func (c *Client) Void(ctx context.Context, id, tx, target string) (TransactionResult, error) {
	if !validID(target) {
		return TransactionResult{}, ErrInvalid
	}
	return c.transact(ctx, id, tx, "VOID", map[string]string{"targetTransactionId": target})
}

// Notification combines a verified transaction event with its delivery ID and attempt number.
type Notification struct {
	NotificationID string
	Attempt        int
	TransactionResult
}

var secretPattern = regexp.MustCompile("^[!-~]{32}$")

// ErrWebhook indicates a failed notification secret check or invalid delivery data.
var ErrWebhook = errors.New("cib: invalid webhook")

// VerifyWebhook checks the secret before parsing the event. Deduplicate deliveries in your database.
func (c *Client) VerifyWebhook(h http.Header, body []byte) (Notification, error) {
	headers := make(http.Header)
	for key, values := range h {
		for _, v := range values {
			headers.Add(key, v)
		}
	}
	_, secret := c.current.credentials()
	if secret == "" || len(headers.Values("X-Notification-Secret")) != 1 || subtle.ConstantTimeCompare([]byte(secret), []byte(headers.Get("X-Notification-Secret"))) != 1 {
		return Notification{}, ErrWebhook
	}
	if len(headers.Values("X-Notification-Id")) > 1 || len(headers.Values("X-Notification-Attempt")) > 1 {
		return Notification{}, ErrWebhook
	}
	n := Notification{NotificationID: headers.Get("X-Notification-Id")}
	if s := headers.Get("X-Notification-Attempt"); len(headers.Values("X-Notification-Attempt")) != 0 {
		attempt, e := strconv.ParseUint(s, 10, 31)
		if e != nil {
			return Notification{}, ErrWebhook
		}
		n.Attempt = int(attempt)
	}
	var envelope struct {
		Merchant *json.RawMessage `json:"merchant"`
	}
	if json.Unmarshal(body, &envelope) != nil {
		return Notification{}, ErrWebhook
	}
	if envelope.Merchant != nil {
		var merchant string
		if json.Unmarshal(*envelope.Merchant, &merchant) != nil || merchant != c.current.MerchantID {
			return Notification{}, ErrWebhook
		}
	}
	if json.Unmarshal(body, &n.TransactionResult) != nil || n.Order.ID == "" || n.Transaction.ID == "" || n.Result == "" ||
		!validResponseNumber(n.Transaction.Amount) || !validOrderAmounts(n.Order) {
		return Notification{}, ErrWebhook
	}
	return n, nil
}
