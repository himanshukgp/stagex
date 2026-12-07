// Package sales is the server-side switch for NEW purchases.
//
// StageX can be online — browsable, priced, reviewable by the payment gateway —
// while public collections are closed. The switch is enforced here, on the
// server, never by hiding buttons: when closed, every request that would start
// a purchase (a registration draft, a seat hold, a booking, a payment order)
// is refused with 403 "sales_closed".
//
// Closing sales deliberately does NOT stop anything already in flight. Signed
// checkout callbacks, the payment.captured webhook, cancellations and Ops
// reconciliation all keep working, so a buyer who paid moments before the
// switch still gets what they paid for (or a refund exception).
//
// A nil *Gate is closed: forgetting to wire it fails safe.
package sales

import "github.com/iig/stagex/backend/internal/platform/httpx"

// ClosedMessage is shown to buyers wherever a purchase would start.
const ClosedMessage = "Online registrations and ticket sales are not open yet. " +
	"Prices and summaries are shown for review; purchases will open soon."

// Gate holds the collections decision and the gateway mode it applies to.
type Gate struct {
	open bool
	mode string // mock | test | live
}

// NewGate builds the gate from configuration.
func NewGate(open bool, mode string) *Gate { return &Gate{open: open, mode: mode} }

// Open reports whether new purchases may start.
func (g *Gate) Open() bool { return g != nil && g.open }

// Mode is the gateway mode orders are created in: mock, test or live.
func (g *Gate) Mode() string {
	if g == nil || g.mode == "" {
		return "mock"
	}
	return g.mode
}

// Require refuses a new purchase while collections are closed.
func (g *Gate) Require() error {
	if g.Open() {
		return nil
	}
	return httpx.NewError(403, "sales_closed", ClosedMessage)
}

// Status is the public answer to "can I buy right now?".
type Status struct {
	Collections string `json:"collections"` // open | closed
	Mode        string `json:"mode"`        // mock | test | live
	Message     string `json:"message,omitempty"`
}

// Status describes the gate for GET /api/payments/status.
func (g *Gate) Status() Status {
	if g.Open() {
		return Status{Collections: "open", Mode: g.Mode()}
	}
	return Status{Collections: "closed", Mode: g.Mode(), Message: ClosedMessage}
}
