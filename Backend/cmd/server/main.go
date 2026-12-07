// Command server is the StageX participant API entrypoint. It wires the
// platform (config, logger, database, auth) to every domain module and starts
// an HTTP server with graceful shutdown.
//
// The wiring here is deliberately explicit — you can read this one file and see
// exactly how a request flows: middleware → route → controller → service →
// repository → Postgres.
package main

import (
	"context"
	"errors"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/iig/stagex/backend/internal/auth"
	"github.com/iig/stagex/backend/internal/catalog"
	"github.com/iig/stagex/backend/internal/certificates"
	"github.com/iig/stagex/backend/internal/config"
	"github.com/iig/stagex/backend/internal/coupons"
	"github.com/iig/stagex/backend/internal/events"
	"github.com/iig/stagex/backend/internal/feedback"
	"github.com/iig/stagex/backend/internal/myevents"
	"github.com/iig/stagex/backend/internal/notifications"
	"github.com/iig/stagex/backend/internal/payments"
	"github.com/iig/stagex/backend/internal/people"
	platauth "github.com/iig/stagex/backend/internal/platform/auth"
	"github.com/iig/stagex/backend/internal/platform/crypto"
	"github.com/iig/stagex/backend/internal/platform/database"
	"github.com/iig/stagex/backend/internal/platform/firebase"
	"github.com/iig/stagex/backend/internal/platform/logger"
	"github.com/iig/stagex/backend/internal/platform/middleware"
	"github.com/iig/stagex/backend/internal/platform/razorpay"
	"github.com/iig/stagex/backend/internal/platform/sales"
	"github.com/iig/stagex/backend/internal/registrations"
	"github.com/iig/stagex/backend/internal/tickets"
)

func main() {
	cfg := config.Load()
	log := logger.New(cfg.LogLevel)

	if err := cfg.Validate(); err != nil {
		log.Error("invalid configuration", "error", err)
		os.Exit(1)
	}

	ctx := context.Background()

	// --- Platform: database ---
	pool, err := database.Connect(ctx, cfg.DatabaseURL)
	if err != nil {
		log.Error("database connection failed", "error", err)
		os.Exit(1)
	}
	defer pool.Close()
	if err := database.Migrate(ctx, pool); err != nil {
		log.Error("migrations failed", "error", err)
		os.Exit(1)
	}
	log.Info("database ready — migrations applied")

	// --- Platform: auth + crypto ---
	tokens := platauth.NewManager(cfg.JWTSecret, cfg.JWTTTL)
	cipher, err := crypto.NewCipher(cfg.AadhaarKey)
	if err != nil {
		log.Error("cipher init failed", "error", err)
		os.Exit(1)
	}
	protect := tokens.Middleware // shorthand for the protected-route middleware

	// --- Domain wiring: repository → service → controller ---
	mux := http.NewServeMux()

	// Auth
	authSvc := auth.NewService(
		auth.NewPgFamilyRepository(pool),
		auth.NewPgOTPRepository(pool),
		tokens, cfg.OTPTTL, cfg.AppEnv != "production",
	)
	if cfg.FirebaseProjectID != "" {
		authSvc.UseFirebaseSignup(firebase.NewVerifier(cfg.FirebaseProjectID).VerifyPhone)
	}
	auth.RegisterRoutes(mux, auth.NewController(authSvc))

	// Catalog (admin master data, read-only)
	catalog.RegisterRoutes(mux, catalog.NewController(catalog.NewService(pool)))

	// Events
	events.RegisterRoutes(mux, events.NewController(events.NewService(events.NewPgRepository(pool))))

	// Coupons
	couponSvc := coupons.NewService(coupons.NewPgRepository(pool))
	coupons.RegisterRoutes(mux, coupons.NewController(couponSvc))

	// People (protected)
	peopleSvc := people.NewService(people.NewPgRepository(pool), cipher)
	people.RegisterRoutes(mux, people.NewController(peopleSvc), protect)

	// One server-side collections switch for both purchase journeys. Closed by
	// default (PAYMENT_COLLECTIONS=closed): new purchases are refused while
	// callbacks, webhooks and reconciliation keep running.
	salesGate := sales.NewGate(cfg.CollectionsOpen(), cfg.GatewayMode())
	log.Info("payment collections", "collections", salesGate.Status().Collections, "mode", salesGate.Mode())

	// Registrations (protected) — reuses the coupon service for pricing
	regSvc := registrations.NewService(registrations.NewPgRepository(pool), couponSvc)
	regSvc.UseSales(salesGate)
	regSvc.UseDraftTTL(cfg.RegistrationDraftTTL)
	registrations.RegisterRoutes(mux, registrations.NewController(regSvc), protect)

	// The default demo uses local payments; both checkout types share one configured gateway.
	paySvc := payments.NewService(payments.NewPgRepository(pool), payments.MockProvider{})
	paySvc.UseSales(salesGate)
	payments.RegisterRoutes(mux, payments.NewController(paySvc), protect)

	// Ticket booking (protected) — seat picker, holds, payment, history and
	// cancellation. It reuses the coupon service for checkout discounts via a
	// tiny adapter, so the two domains stay decoupled.
	ticketSvc := tickets.NewService(
		tickets.NewRepository(pool),
		couponAdapter{couponSvc},
		cfg.SeatHoldTTL, cfg.PaymentGrace,
	)
	ticketSvc.UseSales(salesGate)
	if cfg.PaymentProvider == "razorpay" {
		gateway := razorpay.NewClient(cfg.RazorpayKeyID, cfg.RazorpayKeySecret, nil)
		paySvc.UseRazorpay(gateway)
		ticketSvc.UseRazorpay(gateway)
		mux.Handle("POST /api/payments/webhook", razorpay.Webhook(cfg.RazorpayWebhookSecret, paySvc.SettleWebhook, ticketSvc.SettleWebhook))
	}
	tickets.RegisterRoutes(mux, tickets.NewController(ticketSvc), protect)
	// Housekeeping for lapsed holds. Availability is judged by time on every
	// read, so this only tidies rows — it is never what makes the rule true.
	ticketSvc.StartSweeper(ctx, time.Minute, log)

	// My Events / Certificates / Feedback (protected)
	myevents.RegisterRoutes(mux, myevents.NewController(myevents.NewService(pool)), protect)
	certificates.RegisterRoutes(mux, certificates.NewController(certificates.NewService(pool)), protect)
	feedback.RegisterRoutes(mux, feedback.NewController(feedback.NewService(pool)), protect)
	notifications.RegisterRoutes(mux, notifications.NewController(notifications.NewService(pool)), protect)

	// Health check (public) for docker-compose and load balancers.
	mux.HandleFunc("GET /api/health", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if err := pool.Ping(r.Context()); err != nil {
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(`{"status":"degraded"}`))
			return
		}
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	})

	// --- Middleware chain (outermost first) ---
	handler := middleware.Chain(mux,
		middleware.Recover(log),
		middleware.RequestLogger(log),
		middleware.CORS(cfg.CORSAllowOrigin),
	)

	srv := &http.Server{
		Addr:              ":" + cfg.HTTPPort,
		Handler:           handler,
		ReadHeaderTimeout: 5 * time.Second,
	}

	// --- Start + graceful shutdown ---
	go func() {
		log.Info("stagex api listening", "port", cfg.HTTPPort, "env", cfg.AppEnv)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Error("server error", "error", err)
			os.Exit(1)
		}
	}()

	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGINT, syscall.SIGTERM)
	<-stop
	log.Info("shutting down")

	shutdownCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		log.Error("graceful shutdown failed", "error", err)
	}
}

// couponAdapter narrows the coupons service to the slice the booking flow
// needs. Declaring the dependency as an interface there and adapting it here
// keeps `tickets` from importing `coupons` just for one call.
type couponAdapter struct{ svc *coupons.Service }

func (a couponAdapter) Validate(ctx context.Context, code string, subtotal float64,
	eventID string) (tickets.CouponResult, error) {
	res, err := a.svc.Validate(ctx, code, subtotal, eventID)
	if err != nil {
		return tickets.CouponResult{}, err
	}
	return tickets.CouponResult{
		Valid: res.Valid, Discount: res.Discount, Reason: res.Reason,
	}, nil
}
