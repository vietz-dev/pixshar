package pixshar

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"go.laravel.com/web"
	"golang.org/x/crypto/scrypt"
	"golang.org/x/text/unicode/norm"
)

const week = 7 * 24 * 60 * 60
const dummyHash = "00000000000000000000000000000000:00000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000"

func (a *App) derive(ctx context.Context, password, salt string) ([]byte, error) {
	select {
	case a.HashSlots <- struct{}{}:
		defer func() { <-a.HashSlots }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	return scrypt.Key([]byte(norm.NFKC.String(password)), []byte(salt), 16384, 16, 1, 64)
}

func (a *App) hash(ctx context.Context, password string) (string, error) {
	salt := ID()
	key, err := a.derive(ctx, password, salt)
	return salt + ":" + hex.EncodeToString(key), err
}

func (a *App) verify(ctx context.Context, password, stored string) bool {
	salt, value, ok := strings.Cut(stored, ":")
	expected, err := hex.DecodeString(value)
	if !ok || len(salt) != 32 || len(expected) != 64 || err != nil {
		return false
	}
	actual, err := a.derive(ctx, password, salt)
	return err == nil && hmac.Equal(actual, expected)
}

func (a *App) cipher() (cipher.AEAD, error) {
	key, err := hex.DecodeString(a.EncryptionKey)
	if err != nil || len(key) != 32 {
		return nil, errors.New("invalid gallery encryption key")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

func (a *App) encrypt(password string) (string, error) {
	c, err := a.cipher()
	if err != nil {
		return "", err
	}
	nonce := make([]byte, c.NonceSize())
	rand.Read(nonce)
	payload := c.Seal(nil, nonce, []byte(password), nil)
	ciphertext, tag := payload[:len(payload)-c.Overhead()], payload[len(payload)-c.Overhead():]
	return "enc1:" + hex.EncodeToString(nonce) + ":" + hex.EncodeToString(ciphertext) + ":" + hex.EncodeToString(tag), nil
}

func (a *App) decrypt(password string) (string, error) {
	if !strings.HasPrefix(password, "enc1:") {
		return password, nil
	}
	fields := strings.Split(password, ":")
	if len(fields) != 4 {
		return "", errors.New("invalid gallery password envelope")
	}
	c, err := a.cipher()
	if err != nil {
		return "", err
	}
	nonce, err := hex.DecodeString(fields[1])
	if err != nil || len(nonce) != c.NonceSize() {
		return "", errors.New("invalid gallery password nonce")
	}
	ciphertext, err := hex.DecodeString(fields[2] + fields[3])
	if err != nil {
		return "", err
	}
	plain, err := c.Open(nil, nonce, ciphertext, nil)
	return string(plain), err
}

func (a *App) mac(value string, format *base64.Encoding) string {
	signer := hmac.New(sha256.New, []byte(a.Secret))
	signer.Write([]byte(value))
	return format.EncodeToString(signer.Sum(nil))
}

func (a *App) identityName(suffix string) string {
	name := a.CookiePrefix + "better-auth." + suffix
	if a.Secure {
		return "__Secure-" + name
	}
	return name
}

func (a *App) OwnerSessionCookieNames() []string {
	return []string{a.identityName("session_token"), a.identityName("dont_remember")}
}

func (a *App) readToken(r *web.Request, suffix string) string {
	value := r.CookieValue(a.identityName(suffix))
	if value == "" {
		return ""
	}
	raw, err := url.PathUnescape(value)
	if err != nil {
		return ""
	}
	split := strings.LastIndexByte(raw, '.')
	if split < 1 || split > 128 {
		return ""
	}
	token := raw[:split]
	if !hmac.Equal([]byte(raw[split+1:]), []byte(a.mac(token, base64.StdEncoding))) {
		return ""
	}
	return token
}

func (a *App) withIdentity(response *web.Response, token string, age int) *web.Response {
	return response.WithCookie(a.cookie(a.identityName("session_token"), token+"."+a.mac(token, base64.StdEncoding), age))
}

func (a *App) clearCache(r *web.Request, response *web.Response) *web.Response {
	name := a.identityName("session_data")
	response.WithCookie(a.cookie(name, "", -1))
	for _, cookie := range r.Cookies() {
		if strings.HasPrefix(cookie.Name, name+".") {
			response.WithCookie(a.cookie(cookie.Name, "", -1))
		}
	}
	return response
}

func (a *App) clearIdentity(r *web.Request, response *web.Response) *web.Response {
	return a.clearCache(r, response.WithCookie(a.cookie(a.identityName("session_token"), "", -1)).WithCookie(a.cookie(a.identityName("dont_remember"), "", -1)))
}

type adminSession struct {
	ID, Token, Role            string
	User, Session              Object
	Fresh, Short, Due, Renewed bool
	EmailVerified              bool
	Expires                    time.Time
}

const userJSON = `to_jsonb(u) - ARRAY['native_role'] || jsonb_build_object('role', u.native_role, 'createdAt', to_char(u."createdAt",'YYYY-MM-DD"T"HH24:MI:SS.MS"Z"'), 'updatedAt',to_char(u."updatedAt",'YYYY-MM-DD"T"HH24:MI:SS.MS"Z"'))`
const sessionJSON = `to_jsonb(s) || jsonb_build_object('createdAt', to_char(s."createdAt",'YYYY-MM-DD"T"HH24:MI:SS.MS"Z"'), 'updatedAt', to_char(s."updatedAt",'YYYY-MM-DD"T"HH24:MI:SS.MS"Z"'), 'expiresAt',to_char(s."expiresAt",'YYYY-MM-DD"T"HH24:MI:SS.MS"Z"'))`

func (a *App) session(ctx context.Context, token string) (adminSession, error) {
	s := adminSession{Token: token}
	err := a.DB.QueryRow(ctx, `
        SELECT u.id, u.native_role, u."emailVerified", `+userJSON+`, `+sessionJSON+`,s."expiresAt",
        s."createdAt" > now() - interval '24 hours',
        s."expiresAt"-s."createdAt" <= interval '24 hours',
        s."expiresAt" <= now() + interval '6 days'
        FROM session s JOIN "user" u ON u.id=s."userId"
        WHERE s.token=$1 AND s."expiresAt">now()`, token).Scan(&s.ID, &s.Role, &s.EmailVerified, &s.User, &s.Session, &s.Expires, &s.Fresh, &s.Short, &s.Due)
	return s, err
}

func (a *App) loadAdmin(r *web.Request, skipRefresh bool) (adminSession, error) {
	token := a.readToken(r, "session_token")
	if token == "" {
		return adminSession{}, pgx.ErrNoRows
	}
	s, err := a.session(r, token)
	if err != nil {
		return s, err
	}
	if !a.HostedMode && s.Role != "ADMIN" {
		return adminSession{}, pgx.ErrNoRows
	}
	if a.HostedMode && s.Role != "ADMIN" && !s.EmailVerified {
		return adminSession{}, pgx.ErrNoRows
	}
	if skipRefresh || s.Short || !s.Due || a.readToken(r, "dont_remember") == "true" {
		return s, nil
	}
	renewed := false
	err = pgx.BeginFunc(r, a.DB, func(tx pgx.Tx) error {
		var locked int
		if err := tx.QueryRow(r, "SELECT 1 FROM session WHERE token=$1 FOR UPDATE", token).Scan(&locked); err != nil {
			return err
		}
		tag, err := tx.Exec(r, `UPDATE session SET "expiresAt"=statement_timestamp()+interval '7 days',"updatedAt"=statement_timestamp()
        WHERE token=$1 AND "expiresAt">statement_timestamp() AND "expiresAt"<=statement_timestamp()+interval '6 days'
          AND "expiresAt"-"createdAt">interval '24 hours'`, token)
		renewed = tag.RowsAffected() != 0
		return err
	})
	if err != nil {
		return s, err
	}
	s, err = a.session(r, token)
	s.Renewed = renewed
	return s, err
}

func Admin(next func(*web.Request, adminSession) *web.Response) web.Handler {
	return func(r *web.Request) *web.Response {
		if !validOrigin(r) {
			return problem(403, "Invalid origin")
		}
		s, err := From(r).loadAdmin(r, false)
		if errors.Is(err, pgx.ErrNoRows) {
			return problem(401, "Unauthorized")
		}
		if err != nil {
			return failure(err)
		}
		return next(r, s)
	}
}

func SuperAdmin(next func(*web.Request, adminSession) *web.Response) web.Handler {
	return Admin(func(r *web.Request, s adminSession) *web.Response {
		if s.Role != "ADMIN" {
			return problem(403, "Forbidden")
		}
		return next(r, s)
	})
}

func Owner(next func(*web.Request, string) *web.Response) web.Handler {
	return requireOwner(next, false)
}

func OwnerHidden(next func(*web.Request, string) *web.Response) web.Handler {
	return requireOwner(next, true)
}

func requireOwner(next func(*web.Request, string) *web.Response, hideMissing bool) web.Handler {
	return Admin(func(r *web.Request, s adminSession) *web.Response {
		id := r.PathValue("id")
		var owner string
		err := From(r).DB.QueryRow(r, `SELECT "createdById" FROM event WHERE id=$1`, id).Scan(&owner)
		if errors.Is(err, pgx.ErrNoRows) {
			if hideMissing {
				return problem(403, "Forbidden")
			}
			return problem(404, "Event not found")
		}
		if err != nil {
			return failure(err)
		}
		if owner != s.ID {
			return problem(403, "Forbidden")
		}
		return next(r, id)
	})
}

func authError(status int, code, message string) *web.Response {
	return jsonResponse(Object{"code": code, "message": message}).WithStatus(status)
}

func AuthRateLimit(r *web.Request, next web.Next) *web.Response {
	path, found := strings.CutPrefix(r.URL.Path, "/api/auth/")
	if !found {
		return next(r)
	}
	path = strings.TrimRight(path, "/")
	budget, window := 1000, 10*time.Second
	switch {
	case strings.HasPrefix(path, "sign-in"), strings.HasPrefix(path, "sign-up"), strings.HasPrefix(path, "change-password"), strings.HasPrefix(path, "change-email"):
		budget = 3
	case path == "request-password-reset", path == "send-verification-email", path == "reset-password", path == "verify-email", strings.HasPrefix(path, "forget-password"):
		budget, window = 5, time.Minute
	}
	client := clientIP(r)
	if address, err := netip.ParseAddr(client); err == nil {
		address = address.Unmap()
		if address.IsLoopback() {
			client = "127.0.0.1"
		} else if address.Is6() {
			client = netip.PrefixFrom(address, 64).Masked().String()
		}
	}
	wait := From(r).take("auth:"+path+":"+client, budget, window, true)
	if wait > 0 {
		return web.Text(`{"message":"Too many requests. Please try again later."}`).WithStatus(429).
			WithHeader("Content-Type", "application/octet-stream").
			WithHeader("X-Retry-After", strconv.Itoa(int((wait+time.Second-1)/time.Second)))
	}
	return next(r)
}

func SignIn(r *web.Request) *web.Response {
	if !validOrigin(r) {
		return problem(403, "Invalid origin")
	}
	a := From(r)
	if err := a.Check(); err != nil {
		return failure(err)
	}
	var input struct {
		Email       string  `json:"email"`
		Password    string  `json:"password"`
		RememberMe  *bool   `json:"rememberMe"`
		CallbackURL *string `json:"callbackURL"`
	}
	var err error
	if r.IsJSON() {
		err = r.JSONInto(&input)
	} else {
		err = r.BindInto(&input)
	}
	if err != nil {
		return authError(400, "VALIDATION_ERROR", "Invalid sign-in payload")
	}
	if !strings.Contains(input.Email, "@") {
		return authError(400, "INVALID_EMAIL", "Invalid email")
	}
	var id, role string
	var verified bool
	hash := dummyHash
	err = a.DB.QueryRow(r, `SELECT u.id,a.password,u."emailVerified",u.native_role FROM "user" u JOIN account a ON a."userId"=u.id
        WHERE u.email=$1 AND a."providerId"='credential' AND a.password IS NOT NULL`, strings.ToLower(strings.TrimSpace(input.Email))).Scan(&id, &hash, &verified, &role)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return failure(err)
	}
	if !a.verify(r, input.Password, hash) || id == "" {
		return authError(401, "INVALID_EMAIL_OR_PASSWORD", "Invalid email or password")
	}
	if !a.HostedMode && role != "ADMIN" {
		return authError(401, "INVALID_EMAIL_OR_PASSWORD", "Invalid email or password")
	}
	if a.HostedMode && role != "ADMIN" && !verified {
		return authError(403, "EMAIL_NOT_VERIFIED", "Please verify your email address before signing in")
	}
	if input.CallbackURL != nil && !a.validCallback(*input.CallbackURL) {
		return authError(403, "INVALID_CALLBACK_URL", "Invalid callbackURL")
	}
	remember := input.RememberMe == nil || *input.RememberMe
	lifetime := 24 * time.Hour
	if remember {
		lifetime = 7 * 24 * time.Hour
	}
	// Serialize session issuance with password reset so an in-flight sign-in cannot survive recovery.
	var token string
	var fenceErr *web.Response
	err = pgx.BeginFunc(r, a.DB, func(tx pgx.Tx) error {
		var currentHash, currentRole string
		var currentVerified bool
		err := tx.QueryRow(r, `SELECT a.password, u."emailVerified", u.native_role FROM "user" u JOIN account a ON a."userId"=u.id
            WHERE u.id=$1 AND a."providerId"='credential' AND a.password IS NOT NULL FOR UPDATE OF u, a`, id).Scan(&currentHash, &currentVerified, &currentRole)
		if errors.Is(err, pgx.ErrNoRows) {
			fenceErr = authError(401, "INVALID_EMAIL_OR_PASSWORD", "Invalid email or password")
			return nil
		}
		if err != nil {
			return err
		}
		if currentHash != hash || (!a.HostedMode && currentRole != "ADMIN") {
			fenceErr = authError(401, "INVALID_EMAIL_OR_PASSWORD", "Invalid email or password")
			return nil
		}
		if a.HostedMode && currentRole != "ADMIN" && !currentVerified {
			fenceErr = authError(403, "EMAIL_NOT_VERIFIED", "Please verify your email address before signing in")
			return nil
		}
		token, err = a.issueSession(r, tx, id, lifetime)
		return err
	})
	if err != nil {
		return failure(err)
	}
	if fenceErr != nil {
		return fenceErr
	}
	session, err := a.session(r, token)
	if err != nil {
		return failure(err)
	}
	body := Object{"redirect": false, "token": token, "user": session.User}
	if input.CallbackURL != nil {
		body["url"] = *input.CallbackURL
		body["redirect"] = *input.CallbackURL != ""
	}
	response := jsonResponse(body)
	if input.CallbackURL != nil {
		response.WithHeader("Location", *input.CallbackURL)
	}
	if remember {
		response.WithCookie(a.cookie(a.identityName("dont_remember"), "", -1))
		a.withIdentity(response, token, week)
	} else {
		response.WithCookie(a.cookie(a.identityName("dont_remember"), "true."+a.mac("true", base64.StdEncoding), 0))
		a.withIdentity(response, token, 0)
	}
	return a.clearCache(r, response)
}

func (a *App) validCallback(value string) bool {
	if value == "" {
		return true
	}
	target, err := url.Parse(value)
	if err != nil || strings.Contains(value, "\\") || target.User != nil {
		return false
	}
	if !target.IsAbs() {
		return target.Host == "" && strings.HasPrefix(value, "/") && !strings.HasPrefix(value, "//")
	}
	return target.Scheme+"://"+target.Host == a.Origin
}

func (a *App) issueSession(r *web.Request, sql interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}, id string, lifetime time.Duration) (string, error) {
	token := ID()
	err := sql.QueryRow(r, `INSERT INTO session (id,"userId",token,"expiresAt","createdAt","updatedAt","ipAddress","userAgent")
        VALUES ($1,$2,$3,now()+make_interval(secs=>$4),now(),now(),$5,$6) RETURNING token`,
		ID(), id, token, lifetime.Seconds(), clientIP(r), r.UserAgent()).Scan(&token)
	return token, err
}

func GetSession(r *web.Request) *web.Response {
	a := From(r)
	session, err := a.loadAdmin(r, r.URL.Query().Get("disableRefresh") != "")
	if errors.Is(err, pgx.ErrNoRows) {
		response := jsonResponse(nil)
		if r.CookieValue(a.identityName("session_token")) != "" {
			return a.clearIdentity(r, response)
		}
		return response
	}
	if err != nil {
		return failure(err)
	}
	response := jsonResponse(Object{"session": session.Session, "user": session.User})
	if session.Renewed {
		return a.clearCache(r, a.withIdentity(response, session.Token, max(1, int(time.Until(session.Expires).Seconds()))))
	}
	return response
}

func SignOut(r *web.Request) *web.Response {
	if !validOrigin(r) {
		return problem(403, "Invalid origin")
	}
	a := From(r)
	if token := a.readToken(r, "session_token"); token != "" {
		if _, err := a.DB.Exec(r, "DELETE FROM session WHERE token=$1", token); err != nil {
			return failure(err)
		}
	}
	return a.clearIdentity(r, jsonResponse(Object{"success": true}))
}

func SignUpDisabled(*web.Request) *web.Response {
	return authError(400, "EMAIL_PASSWORD_SIGN_UP_DISABLED", "Email and password sign up is not enabled")
}

type galleryClaims struct {
	EventID string `json:"eventId"`
	Expires int64  `json:"exp"`
	ID      string `json:"jti,omitempty"`
	Version int64  `json:"v,omitempty"`
}

const jwtHeader = "eyJhbGciOiJIUzI1NiJ9"

func (a *App) galleryToken(id string, version int64) string {
	claims, _ := json.Marshal(galleryClaims{EventID: id, Expires: time.Now().Unix() + week, ID: ID(), Version: version})
	signed := jwtHeader + "." + base64.RawURLEncoding.EncodeToString(claims)
	return signed + "." + a.mac(signed, base64.RawURLEncoding)
}

func (a *App) guestID(r *web.Request, slug string) (string, error) {
	token := r.CookieValue(a.CookiePrefix + "gallery_" + slug)
	parts := strings.Split(token, ".")
	if len(parts) != 3 || len(a.Secret) < 32 {
		return "", pgx.ErrNoRows
	}
	if !hmac.Equal([]byte(parts[2]), []byte(a.mac(parts[0]+"."+parts[1], base64.RawURLEncoding))) {
		return "", pgx.ErrNoRows
	}
	header, err := base64.RawURLEncoding.DecodeString(parts[0])
	var metadata struct {
		Algorithm string `json:"alg"`
	}
	if err != nil || json.Unmarshal(header, &metadata) != nil || metadata.Algorithm != "HS256" {
		return "", pgx.ErrNoRows
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	var claims galleryClaims
	if err != nil || json.Unmarshal(payload, &claims) != nil || claims.Expires <= time.Now().Unix()-60 {
		return "", pgx.ErrNoRows
	}
	var id string
	err = a.DB.QueryRow(r, `SELECT id FROM event WHERE slug=$1 AND id=$2 AND native_gallery_password_version=$3 AND status<>'DRAFT'
		AND (NOT native_entitlement_required OR EXISTS (SELECT 1 FROM pixshar_album_purchase p
			WHERE p.event_id=event.id AND p.paid_at IS NOT NULL AND p.expires_at>clock_timestamp()))`, slug, claims.EventID, claims.Version).Scan(&id)
	return id, err
}

func Guest(next func(*web.Request, string) *web.Response) web.Handler {
	return func(r *web.Request) *web.Response {
		if !validOrigin(r) {
			return problem(403, "Invalid origin")
		}
		a := From(r)
		slug := r.PathValue("slug")
		id, err := a.guestID(r, slug)
		if errors.Is(err, pgx.ErrNoRows) {
			if r.CookieValue(a.CookiePrefix+"gallery_"+slug) == "" {
				return problem(401, "Gallery session required")
			}
			return problem(401, "Invalid gallery session")
		}
		if err != nil {
			return failure(err)
		}
		return next(r, id)
	}
}
