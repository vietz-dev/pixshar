package pixshar

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"log"
	"net/http"
	"net/mail"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	laravel "go.laravel.com"
	"go.laravel.com/config"
	"go.laravel.com/web"
)

type Object = map[string]any

type App struct {
	ops                                                 metrics
	MetricsPort                                         int
	MetricsHost                                         string
	DB                                                  *pgxpool.Pool
	S3                                                  *s3.Client
	Browser                                             *s3.PresignClient
	Bucket, Secret, EncryptionKey, Origin, CookiePrefix string
	Secure, FlyClientIP, HostedMode, PaidAlbumsEnabled  bool
	ManualAlbumActivationEnabled                        bool
	StripeTestCheckoutEnabled, StorefrontEnabled        bool
	stripeActivationReady                               bool
	stripeWebhookSecret, stripeTaxBasis                 string
	stripeCheckout                                      stripeCheckoutClient
	Mail                                                Mailer
	HashSlots                                           chan struct{}
	StreamSlots                                         chan struct{}
	liveMu                                              sync.Mutex
	livePhotos                                          map[string]*photoSnapshot
	guestStreams                                        map[[32]byte]int
	limitsMu                                            sync.Mutex
	limits                                              map[string]quota
	sweptAt                                             time.Time
	initErr, settingsErr                                error
	Tool, AdminEmail, AdminPassword                     string
	SupportEmail, PrivacyURL, TermsURL                  string
	PartBytes                                           int64
	DebounceMax                                         time.Duration
	Debounce                                            time.Duration
}

func New(env *config.Env) *App {
	endpoint := env.String("S3_ENDPOINT", "")
	public := env.String("S3_PUBLIC_ENDPOINT", endpoint)
	client := func(server string) *s3.Client {
		return s3.New(s3.Options{
			BaseEndpoint:               aws.String(server),
			Region:                     env.String("S3_REGION", "us-east-1"),
			UsePathStyle:               env.Bool("S3_FORCE_PATH_STYLE", true),
			Credentials:                credentials.NewStaticCredentialsProvider(env.String("S3_ACCESS_KEY", ""), env.String("S3_SECRET_KEY", ""), ""),
			RequestChecksumCalculation: aws.RequestChecksumCalculationWhenRequired,
			ResponseChecksumValidation: aws.ResponseChecksumValidationWhenRequired,
		})
	}
	app := &App{
		settingsErr: validateRuntime(env),
		MetricsPort: env.Int("PIXSHAR_METRICS_PORT", 0), MetricsHost: env.String("PIXSHAR_METRICS_HOST", "127.0.0.1"),
		ops: metrics{counts: map[string]uint64{}},

		S3: client(endpoint), Browser: s3.NewPresignClient(client(public)), Bucket: env.String("S3_BUCKET", ""),
		Secret: env.String("BETTER_AUTH_SECRET", ""), EncryptionKey: env.String("GALLERY_ENCRYPTION_KEY", ""),
		Origin: strings.TrimRight(env.String("APP_URL", ""), "/"), CookiePrefix: env.String("PIXSHAR_COOKIE_PREFIX", ""),
		Secure: env.Bool("PIXSHAR_SECURE_COOKIES", true), FlyClientIP: env.Bool("PIXSHAR_FLY_CLIENT_IP", false), HostedMode: env.Bool("PIXSHAR_HOSTED_MODE", false), PaidAlbumsEnabled: env.Bool("PIXSHAR_PAID_ALBUMS_ENABLED", false), ManualAlbumActivationEnabled: env.Bool("PIXSHAR_MANUAL_ALBUM_ACTIVATION_ENABLED", false), Mail: newMailer(env), HashSlots: make(chan struct{}, 4), StreamSlots: make(chan struct{}, 256),
		limits: make(map[string]quota), livePhotos: make(map[string]*photoSnapshot), guestStreams: make(map[[32]byte]int), Tool: env.String("PIXSHAR_MAGICK", "magick"), AdminEmail: env.String("ADMIN_EMAIL", ""),
		AdminPassword: env.String("ADMIN_PASSWORD", ""), SupportEmail: strings.TrimSpace(env.String("PIXSHAR_SUPPORT_EMAIL", "")), PartBytes: int64(env.Int("DOWNLOAD_MAX_PART_BYTES", 2147483648)),
		Debounce:    time.Duration(env.Int("DOWNLOAD_DEBOUNCE_SECONDS", 60)) * time.Second,
		DebounceMax: time.Duration(env.Int("DOWNLOAD_MAX_WAIT_SECONDS", 120)) * time.Second,
	}
	app.StripeTestCheckoutEnabled = env.Bool("PIXSHAR_STRIPE_TEST_CHECKOUT_ENABLED", false)
	app.StorefrontEnabled = env.Bool("PIXSHAR_STOREFRONT_ENABLED", false)
	app.PrivacyURL = env.String("PIXSHAR_PRIVACY_URL", "")
	app.TermsURL = env.String("PIXSHAR_TERMS_URL", "")
	app.stripeActivationReady = env.Bool("PIXSHAR_STRIPE_TEST_ACTIVATION_ENABLED", false)
	app.stripeWebhookSecret = env.String("PIXSHAR_STRIPE_WEBHOOK_SECRET", "")
	app.stripeTaxBasis = env.String("PIXSHAR_STRIPE_TAX_BASIS", "")
	app.stripeCheckout = stripeCheckoutClient{
		endpoint: "https://api.stripe.com", key: env.String("PIXSHAR_STRIPE_TEST_SECRET_KEY", ""), http: &http.Client{Timeout: 15 * time.Second},
		automaticTax: env.Bool("PIXSHAR_STRIPE_AUTOMATIC_TAX_ENABLED", false), invoiceCreation: env.Bool("PIXSHAR_STRIPE_INVOICE_CREATION_ENABLED", false),
	}
	url := env.String("DATABASE_URL", "")
	if url == "" {
		app.initErr = errors.New("DATABASE_URL is required")
		return app
	}
	pool, err := pgxpool.ParseConfig(url)
	if err != nil {
		app.initErr = errors.New("invalid DATABASE_URL")
		return app
	}
	if schema, present := pool.ConnConfig.RuntimeParams["schema"]; present {
		if schema != "public" {
			app.initErr = errors.New("DATABASE_URL schema must be public")
			return app
		}
		delete(pool.ConnConfig.RuntimeParams, "schema")
	}
	pool.MaxConns = 16
	pool.ConnConfig.RuntimeParams["timezone"] = "UTC"
	app.DB, app.initErr = pgxpool.NewWithConfig(context.Background(), pool)
	return app
}

func validateRuntime(env *config.Env) error {
	for _, name := range []string{"PIXSHAR_PRIVACY_URL", "PIXSHAR_TERMS_URL"} {
		value := env.String(name, "")
		if value == "" {
			continue
		}
		parsed, err := url.Parse(value)
		if err != nil || parsed.Scheme != "https" || parsed.Hostname() == "" || parsed.User != nil {
			return errors.New("invalid " + name)
		}
	}

	support := strings.TrimSpace(env.String("PIXSHAR_SUPPORT_EMAIL", ""))
	if support != "" {
		address, err := mail.ParseAddress(support)
		if err != nil || len(support) > 254 || address.Address != support || strings.Count(support, "@") != 1 || strings.ContainsAny(support, "\r\n") {
			return errors.New("invalid PIXSHAR_SUPPORT_EMAIL")
		}
		domain := strings.SplitN(support, "@", 2)[1]
		for _, c := range domain {
			if (c < 'a' || c > 'z') && (c < 'A' || c > 'Z') && (c < '0' || c > '9') && c != '.' && c != '-' {
				return errors.New("invalid PIXSHAR_SUPPORT_EMAIL")
			}
		}
	}
	if env.Bool("PIXSHAR_STRIPE_TEST_ACTIVATION_ENABLED", false) && !env.Bool("PIXSHAR_STRIPE_TEST_CHECKOUT_ENABLED", false) {
		return errors.New("Stripe test activation requires test checkout")
	}
	if env.Bool("PIXSHAR_STRIPE_TEST_CHECKOUT_ENABLED", false) {
		if !env.Bool("PIXSHAR_PAID_ALBUMS_ENABLED", false) || !env.Bool("PIXSHAR_HOSTED_MODE", false) || env.Bool("PIXSHAR_MANUAL_ALBUM_ACTIVATION_ENABLED", false) ||
			!strings.HasPrefix(env.String("PIXSHAR_STRIPE_TEST_SECRET_KEY", ""), "sk_test_") ||
			!strings.HasPrefix(env.String("PIXSHAR_STRIPE_WEBHOOK_SECRET", ""), "whsec_") ||
			strings.TrimSpace(env.String("PIXSHAR_STRIPE_TAX_BASIS", "")) == "" {
			return errors.New("Stripe test checkout requires hosted paid albums, test credentials and a tax basis")
		}
	}
	if env.Bool("PIXSHAR_MANUAL_ALBUM_ACTIVATION_ENABLED", false) && !env.Bool("PIXSHAR_PAID_ALBUMS_ENABLED", false) {
		return errors.New("manual album activation requires paid albums")
	}
	if env.Bool("PIXSHAR_PAID_ALBUMS_ENABLED", false) && !env.Bool("PIXSHAR_HOSTED_MODE", false) {
		return errors.New("paid albums require hosted mode")
	}
	for _, name := range []string{"APP_URL", "GALLERY_ENCRYPTION_KEY", "S3_ENDPOINT", "S3_ACCESS_KEY", "S3_SECRET_KEY", "S3_BUCKET", "S3_REGION"} {
		if strings.TrimSpace(env.String(name, "")) == "" {
			return errors.New(name + " is required")
		}
	}
	for _, name := range []string{"APP_URL", "S3_ENDPOINT", "S3_PUBLIC_ENDPOINT"} {
		value := env.String(name, "")
		if name == "S3_PUBLIC_ENDPOINT" && value == "" {
			continue
		}
		parsed, err := url.Parse(value)
		if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" || parsed.Hostname() == "" || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" || (name == "APP_URL" && parsed.Path != "" && parsed.Path != "/") {
			return errors.New("invalid " + name)
		}
	}
	key, err := hex.DecodeString(env.String("GALLERY_ENCRYPTION_KEY", ""))
	if err != nil || len(key) != 32 {
		return errors.New("invalid GALLERY_ENCRYPTION_KEY")
	}
	if env.Bool("PIXSHAR_HOSTED_MODE", false) {
		host := strings.TrimSpace(env.String("SMTP_HOST", ""))
		if host != "" && !env.Bool("SMTP_TLS", true) && !isLocalSMTPHost(host) {
			return errors.New("SMTP_TLS cannot be disabled for non-local SMTP hosts")
		}
		if newMailer(env) == nil {
			return errors.New("hosted mode requires SMTP_HOST and SMTP_FROM or PIXSHAR_MAIL_OUTBOX_DIR")
		}
	}
	return nil
}

func (a *App) Check() error {
	if a.initErr != nil {
		return a.initErr
	}
	if a.settingsErr != nil {
		return a.settingsErr
	}
	if len(a.Secret) < 32 {
		return errors.New("BETTER_AUTH_SECRET must have at least 32 bytes")
	}
	if a.Bucket == "" {
		return errors.New("S3_BUCKET is required")
	}
	return nil
}

func From(ctx context.Context) *App { return laravel.ServicesOf[*App](ctx) }

func ID() string {
	var raw [16]byte
	rand.Read(raw[:])
	return hex.EncodeToString(raw[:])
}

func Health(*web.Request) *web.Response { return web.JSON(Object{"status": "ok"}) }

func jsonResponse(body any) *web.Response {
	return web.JSON(body).WithHeader("Cache-Control", "private, no-store")
}

func problem(status int, message string) *web.Response {
	return jsonResponse(Object{"error": message}).WithStatus(status)
}

// Round up, so a client that waits this long finds the limit reset.
func retryAfter(wait time.Duration) string {
	return strconv.Itoa(int((wait + time.Second - 1) / time.Second))
}

func failure(err error) *web.Response {
	log.Printf("Pixshar request failed: %v", err)
	return problem(http.StatusInternalServerError, "Internal server error")
}

func object(r *web.Request, sql string, args ...any) (Object, error) {
	var value Object
	err := From(r).DB.QueryRow(r, sql, args...).Scan(&value)
	return value, err
}

func objects(r *web.Request, sql string, args ...any) ([]Object, error) {
	rows, err := From(r).DB.Query(r, sql, args...)
	if err != nil {
		return nil, err
	}
	values, err := pgx.CollectRows(rows, pgx.RowTo[Object])
	if values == nil {
		values = []Object{}
	}
	return values, err
}

type quota struct {
	until  time.Time
	used   int
	checks *pendingQuotaChecks
}

type pendingQuotaChecks struct {
	count   int
	settled chan struct{}
}

func (a *App) take(key string, max int, window time.Duration, slide bool) time.Duration {
	a.limitsMu.Lock()
	defer a.limitsMu.Unlock()
	_, wait := a.takeLocked(key, max, window, slide)
	return wait
}

func (a *App) takeLocked(key string, max int, window time.Duration, slide bool) (quota, time.Duration) {
	now := time.Now()
	if now.Sub(a.sweptAt) > time.Minute {
		for key, bucket := range a.limits {
			if !now.Before(bucket.until) {
				delete(a.limits, key)
			}
		}
		a.sweptAt = now
	}
	bucket, exists := a.limits[key]
	if !exists && len(a.limits) >= 100000 {
		return quota{}, window
	}
	if !now.Before(bucket.until) {
		bucket = quota{until: now.Add(window)}
	}
	if bucket.used >= max {
		return bucket, bucket.until.Sub(now)
	}
	bucket.used++
	if slide {
		bucket.until = now.Add(window)
	}
	a.limits[key] = bucket
	return bucket, 0
}

// reserveGalleryGuess returns nil and the remaining wait when the address has no password checks left.
func (a *App) reserveGalleryGuess(ctx context.Context, slug, address string) (func(correct bool), time.Duration) {
	const maxGuesses = 5
	if wait := a.take("unlock-total:"+address, 120, time.Minute, false); wait > 0 {
		return nil, wait
	}
	key := "unlock:" + slug + ":" + address
	for ctx.Err() == nil {
		a.limitsMu.Lock()
		bucket, wait := a.takeLocked(key, maxGuesses, time.Minute, false)
		if wait == 0 {
			if bucket.checks == nil {
				bucket.checks = &pendingQuotaChecks{}
			}
			bucket.checks.count++
			a.limits[key] = bucket
			a.limitsMu.Unlock()
			return func(correct bool) { a.finishGalleryGuess(key, bucket.checks, correct) }, 0
		}
		// Pending checks may return slots. Wait rather than rejecting a burst of correct passwords.
		if bucket.checks == nil || bucket.used-bucket.checks.count >= maxGuesses {
			a.limitsMu.Unlock()
			return nil, wait
		}
		if bucket.checks.settled == nil {
			bucket.checks.settled = make(chan struct{})
		}
		settled := bucket.checks.settled
		a.limitsMu.Unlock()
		select {
		case <-settled:
		case <-ctx.Done():
			return nil, 0
		}
	}
	return nil, 0
}

func (a *App) finishGalleryGuess(key string, checks *pendingQuotaChecks, correct bool) {
	a.limitsMu.Lock()
	defer a.limitsMu.Unlock()
	checks.count--
	if checks.settled != nil {
		close(checks.settled)
		checks.settled = nil
	}
	// A success from an expired window must not return a slot to its replacement.
	if bucket := a.limits[key]; correct && bucket.checks == checks {
		bucket.used--
		a.limits[key] = bucket
	}
}

func validOrigin(r *web.Request) bool {
	switch r.Method {
	case http.MethodGet, http.MethodHead, http.MethodOptions:
		return true
	}
	if origin := r.Header.Get("Origin"); origin != "" {
		return origin == From(r).Origin
	}
	return r.Header.Get("Sec-Fetch-Site") != "cross-site"
}

func (a *App) cookie(name, value string, maxAge int) *http.Cookie {
	return &http.Cookie{Name: name, Value: value, Path: "/", HttpOnly: true, Secure: a.Secure, SameSite: http.SameSiteLaxMode, MaxAge: maxAge}
}

func clientIP(r *web.Request) string {
	if !From(r).FlyClientIP {
		return r.IP()
	}
	values := r.Header.Values("Fly-Client-IP")
	if len(values) != 1 {
		return "invalid-fly-client-ip"
	}
	address, err := netip.ParseAddr(strings.TrimSpace(values[0]))
	if err != nil {
		return "invalid-fly-client-ip"
	}
	return address.Unmap().String()
}

func throttle(r *web.Request, scope string, budget int) *web.Response {
	if wait := From(r).take(scope+":"+clientIP(r), budget, time.Minute, false); wait > 0 {
		return problem(429, "Too many requests. Please try again later.").WithHeader("Retry-After", retryAfter(wait))
	}
	return nil
}
