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
}

type Repository interface {
	WithRegistration(context.Context, string, string, func(*regInfo, ledger) error) error
	OwnerByGatewayOrder(context.Context, string) (regID, familyID string, err error)
}

type pgRepository struct{ pool *pgxpool.Pool }

func NewPgRepository(pool *pgxpool.Pool) Repository { return &pgRepository{pool} }

type pgLedger struct {
	tx    pgx.Tx
	regID string
}

func (r *pgRepository) WithRegistration(ctx context.Context, regID, familyID string, fn func(*regInfo, ledger) error) error {
	return pgx.BeginFunc(ctx, r.pool, func(tx pgx.Tx) error {
		var reg regInfo
		err := tx.QueryRow(ctx, `SELECT total,status FROM registrations WHERE id=$1 AND family_id=$2 FOR UPDATE`, regID, familyID).Scan(&reg.Total, &reg.Status)
		if errors.Is(err, pgx.ErrNoRows) {
			return httpx.ErrNotFound("registration not found")
		}
		if err != nil {
			return err
		}
		return fn(&reg, &pgLedger{tx, regID})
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

func (l *pgLedger) SetRegistrationStatus(ctx context.Context, status string, heldUntil *time.Time) error {
	_, err := l.tx.Exec(ctx, `UPDATE registrations SET status=$2,held_until=$3,updated_at=now() WHERE id=$1`, l.regID, status, heldUntil)
	return err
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
