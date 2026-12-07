package payments

import (
	"context"
	"errors"
	"time"

	"github.com/iig/stagex/backend/internal/paymentexceptions"
	"github.com/iig/stagex/backend/internal/platform/httpx"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type regInfo struct {
	Total  float64
	Status string
	// Expired is true for a pending/held draft whose expires_at has passed
	// (database clock). It no longer holds its places or accepts new orders.
	Expired bool
}

type paymentRecord struct {
	OrderRef, Provider, Status, PaymentID string
	Amount                                float64
	Attempt                               int
}

// A ledger is scoped to a locked registration for the lifetime of the transaction.
type ledger interface {
	AttemptCount(context.Context) (int, error)
	CheckoutOrder(context.Context, string) (*paymentRecord, error)
	Create(context.Context, paymentRecord) error
	MarkPaid(context.Context, paymentRecord, string) error
	MarkMockPaymentsPaid(context.Context) error
	SetRegistrationStatus(context.Context, string, *time.Time) error
	// FileException records captured money this registration cannot take.
	FileException(ctx context.Context, order paymentRecord, paymentID, reason string) error
	// Revive reports whether an EXPIRED draft can still be honoured: the event
	// has room for its entries again and none of its people has meanwhile
	// taken the same category elsewhere. Runs under the event capacity lock.
	Revive(context.Context) (bool, error)
}

type Repository interface {
	WithRegistration(context.Context, string, string, func(*regInfo, ledger) error) error
	OwnerByGatewayOrder(context.Context, string) (regID, familyID string, err error)
}

type pgRepository struct{ pool *pgxpool.Pool }

func NewPgRepository(pool *pgxpool.Pool) Repository { return &pgRepository{pool} }

type pgLedger struct {
	tx             pgx.Tx
	regID, eventID string
}

// WithRegistration locks the registration's event capacity and THEN the
// registration row, the same order every occupancy-changing path uses
// (drafts, discards, offline entries), so they serialize without deadlocks.
func (r *pgRepository) WithRegistration(ctx context.Context, regID, familyID string, fn func(*regInfo, ledger) error) error {
	return pgx.BeginFunc(ctx, r.pool, func(tx pgx.Tx) error {
		var eventID string
		err := tx.QueryRow(ctx, `SELECT event_id FROM registrations WHERE id=$1 AND family_id=$2`, regID, familyID).Scan(&eventID)
		if errors.Is(err, pgx.ErrNoRows) {
			return httpx.ErrNotFound("registration not found")
		}
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `SELECT stagex_lock_event_capacity($1)`, eventID); err != nil {
			return err
		}
		var reg regInfo
		if err := tx.QueryRow(ctx, `SELECT total, status,
				status IN ('pending','held') AND NOT COALESCE(expires_at > now(), false)
			FROM registrations WHERE id=$1 FOR UPDATE`, regID).Scan(&reg.Total, &reg.Status, &reg.Expired); err != nil {
			return err
		}
		return fn(&reg, &pgLedger{tx, regID, eventID})
	})
}

// Early releases used the razorpay provider default for order_mock_ references.
const gatewayOrderFilter = `p.provider='razorpay' AND left(p.order_ref,11)<>'order_mock_'`

func (r *pgRepository) OwnerByGatewayOrder(ctx context.Context, orderRef string) (string, string, error) {
	var regID, familyID string
	err := r.pool.QueryRow(ctx, `SELECT r.id,r.family_id FROM payments p JOIN registrations r ON r.id=p.registration_id
		WHERE p.order_ref=$1 AND `+gatewayOrderFilter, orderRef).Scan(&regID, &familyID)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", "", nil
	}
	return regID, familyID, err
}

func (l *pgLedger) AttemptCount(ctx context.Context) (int, error) {
	var n int
	err := l.tx.QueryRow(ctx, `SELECT COUNT(*) FROM payments WHERE registration_id=$1`, l.regID).Scan(&n)
	return n, err
}

// An empty order reference retrieves the open order for a checkout retry.
func (l *pgLedger) CheckoutOrder(ctx context.Context, ref string) (*paymentRecord, error) {
	var p paymentRecord
	err := l.tx.QueryRow(ctx, `SELECT p.order_ref,p.provider,p.status,COALESCE(p.payment_id,''),p.amount,p.attempt
		FROM payments p WHERE p.registration_id=$1 AND (p.provider='free' OR (`+gatewayOrderFilter+`))
		AND (($2='' AND p.status='created') OR p.order_ref=$2) ORDER BY attempt DESC,created_at DESC LIMIT 1`, l.regID, ref).Scan(&p.OrderRef, &p.Provider, &p.Status, &p.PaymentID, &p.Amount, &p.Attempt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	return &p, err
}

func (l *pgLedger) Create(ctx context.Context, p paymentRecord) error {
	_, err := l.tx.Exec(ctx, `INSERT INTO payments (registration_id,provider,order_ref,amount,attempt,status)
		VALUES ($1,$2,$3,$4,$5,'created')`, l.regID, p.Provider, p.OrderRef, p.Amount, p.Attempt)
	return err
}

func (l *pgLedger) MarkPaid(ctx context.Context, p paymentRecord, paymentID string) error {
	res, err := l.tx.Exec(ctx, `UPDATE payments SET status='success',payment_id=NULLIF($4,'')
		WHERE registration_id=$1 AND provider=$2 AND order_ref=$3 AND status='created'`, l.regID, p.Provider, p.OrderRef, paymentID)
	if err != nil {
		return err
	}
	if res.RowsAffected() != 1 {
		return httpx.ErrConflict("payment order is no longer open")
	}
	return nil
}

func (l *pgLedger) MarkMockPaymentsPaid(ctx context.Context) error {
	_, err := l.tx.Exec(ctx, `UPDATE payments SET status='success' WHERE registration_id=$1 AND (provider='mock' OR left(order_ref,11)='order_mock_')`, l.regID)
	return err
}

// SetRegistrationStatus moves the registration on. A mock "held" retry
// window also keeps the draft payable (and its places reserved) until then.
func (l *pgLedger) SetRegistrationStatus(ctx context.Context, status string, heldUntil *time.Time) error {
	_, err := l.tx.Exec(ctx, `UPDATE registrations SET status=$2, held_until=$3,
		expires_at = CASE WHEN $3::timestamptz IS NULL THEN expires_at ELSE GREATEST(expires_at, $3::timestamptz) END,
		updated_at=now() WHERE id=$1`, l.regID, status, heldUntil)
	return err
}

func (l *pgLedger) Revive(ctx context.Context) (bool, error) {
	var taken bool
	if err := l.tx.QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1 FROM entries mine
			JOIN entries other ON other.person_id = mine.person_id
			                  AND other.event_category_id = mine.event_category_id
			                  AND other.registration_id <> mine.registration_id
			                  AND other.status = 'active'
			JOIN registrations r ON r.id = other.registration_id
			WHERE mine.registration_id = $1 AND mine.status = 'active'
			  AND (r.status = 'paid' OR (r.status IN ('pending','held') AND r.expires_at > now())))`,
		l.regID).Scan(&taken); err != nil || taken {
		return false, err
	}
	var room bool
	err := l.tx.QueryRow(ctx, `SELECT stagex_claim_capacity($1,
		(SELECT count(*)::int FROM entries WHERE registration_id=$2 AND status='active'))`, l.eventID, l.regID).Scan(&room)
	return room, err
}

func (l *pgLedger) FileException(ctx context.Context, p paymentRecord, paymentID, reason string) error {
	var familyID string
	if err := l.tx.QueryRow(ctx, `SELECT family_id FROM registrations WHERE id=$1`, l.regID).Scan(&familyID); err != nil {
		return err
	}
	return paymentexceptions.File(ctx, l.tx, paymentexceptions.Exception{
		Kind: paymentexceptions.KindRegistration, PurchaseID: l.regID, FamilyID: familyID,
		OrderRef: p.OrderRef, PaymentID: paymentID, Amount: p.Amount, Reason: reason,
	})
}
