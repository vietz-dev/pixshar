package pixshar

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/mail"
	"net/url"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"go.laravel.com/web"
)

const (
	verifyEmailPrefix   = "verify-email:"
	resetPasswordPrefix = "reset-password:"
	verifyTokenTTL      = 24 * time.Hour
	resetTokenTTL       = time.Hour
)

func generateOpaqueToken() (raw string, digest string, err error) {
	var buf [32]byte
	if _, err = rand.Read(buf[:]); err != nil {
		return "", "", err
	}
	raw = hex.EncodeToString(buf[:])
	sum := sha256.Sum256([]byte(raw))
	digest = hex.EncodeToString(sum[:])
	return raw, digest, nil
}

func hashOpaqueToken(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}

func normalizeEmail(raw string) (string, bool) {
	trimmed := strings.TrimSpace(strings.ToLower(raw))
	if trimmed == "" || len(trimmed) > 254 {
		return "", false
	}
	addr, err := mail.ParseAddress(trimmed)
	if err != nil || addr.Address != trimmed || !strings.Contains(trimmed, "@") {
		return "", false
	}
	local, domain, ok := strings.Cut(trimmed, "@")
	if !ok || local == "" || domain == "" || !strings.Contains(domain, ".") {
		return "", false
	}
	return trimmed, true
}

func (a *App) replaceVerificationToken(ctx context.Context, tx pgx.Tx, identifier string, ttl time.Duration) (string, error) {
	raw, digest, err := generateOpaqueToken()
	if err != nil {
		return "", err
	}
	_, err = tx.Exec(ctx, `INSERT INTO verification (id, identifier, value, "expiresAt", "createdAt", "updatedAt")
        VALUES ($1, $2, $3, now() + make_interval(secs=>$4), now(), now())
        ON CONFLICT (identifier) WHERE identifier LIKE 'verify-email:%' OR identifier LIKE 'reset-password:%' DO UPDATE SET
            id = excluded.id,
            value = excluded.value,
            "expiresAt" = excluded."expiresAt",
            "updatedAt" = now()`,
		ID(), identifier, digest, ttl.Seconds())
	return raw, err
}

func (a *App) sendVerificationMail(ctx context.Context, email, token string) error {
	if a.Mail == nil {
		return errors.New("mail transport is not configured")
	}
	link := a.Origin + "/auth/verify-email?token=" + url.QueryEscape(token)
	return a.Mail.Send(ctx, MailMessage{
		To:        email,
		Subject:   "Verify your Pixshar email",
		ActionURL: link,
		Kind:      "verify-email",
		Text:      fmt.Sprintf("Confirm your email address to activate your Pixshar account:\n\n%s\n\nThis link expires in 24 hours.", link),
	})
}

func (a *App) sendPasswordResetMail(ctx context.Context, email, token string) error {
	if a.Mail == nil {
		return errors.New("mail transport is not configured")
	}
	link := a.Origin + "/auth/reset-password?token=" + url.QueryEscape(token)
	return a.Mail.Send(ctx, MailMessage{
		To:        email,
		Subject:   "Reset your Pixshar password",
		ActionURL: link,
		Kind:      "reset-password",
		Text:      fmt.Sprintf("Use this single-use link to set a new Pixshar password:\n\n%s\n\nThis link expires in 1 hour. If you did not request it, you can ignore this message.", link),
	})
}

func SignUp(r *web.Request) *web.Response {
	a := From(r)
	if !a.HostedMode {
		return SignUpDisabled(r)
	}
	if !validOrigin(r) {
		return problem(403, "Invalid origin")
	}
	if err := a.Check(); err != nil {
		return failure(err)
	}
	var input struct {
		Email string `json:"email"`
		Name  string `json:"name"`
	}
	if r.JSONInto(&input) != nil {
		return authError(400, "VALIDATION_ERROR", "Invalid sign-up payload")
	}
	email, ok := normalizeEmail(input.Email)
	if !ok {
		return authError(400, "INVALID_EMAIL", "Invalid email")
	}
	name := strings.TrimSpace(input.Name)
	if textLength(name) > 100 {
		return authError(400, "VALIDATION_ERROR", "Name must be at most 100 characters")
	}
	if name == "" {
		name, _, _ = strings.Cut(email, "@")
	}
	// Reserve the configured admin email so public signup can never claim or collide with it.
	if a.AdminEmail != "" && email == strings.ToLower(strings.TrimSpace(a.AdminEmail)) {
		return jsonResponse(Object{"status": true, "verificationRequired": true}).WithStatus(201)
	}

	// Store no password before mailbox proof; the mailbox holder sets their first password on VerifyEmail POST.
	var tokenToSend string
	err := pgx.BeginFunc(r, a.DB, func(tx pgx.Tx) error {
		var userID string
		err := tx.QueryRow(r, `INSERT INTO "user"(id, email, "emailVerified", name, native_role, "createdAt", "updatedAt")
            VALUES ($1, $2, false, $3, 'OWNER', now(), now()) ON CONFLICT (email) DO NOTHING RETURNING id`,
			ID(), email, name).Scan(&userID)
		if errors.Is(err, pgx.ErrNoRows) {
			var existingID, role string
			var verified, hasCredential bool
			if err := tx.QueryRow(r, `SELECT u.id, u.native_role, u."emailVerified",
                EXISTS(SELECT 1 FROM account a WHERE a."userId"=u.id AND a."providerId"='credential')
                FROM "user" u WHERE u.email=$1 FOR UPDATE OF u`, email).Scan(&existingID, &role, &verified, &hasCredential); err != nil {
				return err
			}
			if role != "OWNER" || verified || hasCredential {
				return nil
			}
			tokenToSend, err = a.replaceVerificationToken(r, tx, verifyEmailPrefix+existingID, verifyTokenTTL)
			return err
		}
		if err != nil {
			return err
		}
		tokenToSend, err = a.replaceVerificationToken(r, tx, verifyEmailPrefix+userID, verifyTokenTTL)
		return err
	})
	if err != nil {
		return failure(err)
	}
	if tokenToSend != "" {
		if err := a.sendVerificationMail(r, email, tokenToSend); err != nil {
			return failure(err)
		}
	}
	return jsonResponse(Object{"status": true, "verificationRequired": true}).WithStatus(201)
}

func SendVerificationEmail(r *web.Request) *web.Response {
	a := From(r)
	if !a.HostedMode {
		return AuthDisabled(r)
	}
	if !validOrigin(r) {
		return problem(403, "Invalid origin")
	}
	if err := a.Check(); err != nil {
		return failure(err)
	}
	var input struct {
		Email string `json:"email"`
	}
	if r.JSONInto(&input) != nil {
		return authError(400, "VALIDATION_ERROR", "Invalid request payload")
	}
	email, ok := normalizeEmail(input.Email)
	if !ok {
		return authError(400, "INVALID_EMAIL", "Invalid email")
	}
	var tokenToSend string
	err := pgx.BeginFunc(r, a.DB, func(tx pgx.Tx) error {
		var userID, role string
		var verified, hasCredential bool
		err := tx.QueryRow(r, `SELECT u.id, u.native_role, u."emailVerified",
            EXISTS(SELECT 1 FROM account a WHERE a."userId"=u.id AND a."providerId"='credential')
            FROM "user" u WHERE u.email=$1 FOR UPDATE OF u`, email).Scan(&userID, &role, &verified, &hasCredential)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if role != "OWNER" || verified || hasCredential {
			return nil
		}
		tokenToSend, err = a.replaceVerificationToken(r, tx, verifyEmailPrefix+userID, verifyTokenTTL)
		return err
	})
	if err != nil {
		return failure(err)
	}
	if tokenToSend != "" {
		if err := a.sendVerificationMail(r, email, tokenToSend); err != nil {
			return failure(err)
		}
	}
	return jsonResponse(Object{"status": true})
}

func VerifyEmail(r *web.Request) *web.Response {
	a := From(r)
	if !a.HostedMode {
		return AuthDisabled(r)
	}
	// GET is strictly non-mutating so link previews cannot consume or complete verification.
	if r.Method == "GET" {
		token := strings.TrimSpace(r.URL.Query().Get("token"))
		if len(token) != 64 {
			return authError(400, "INVALID_TOKEN", "Invalid or expired verification link")
		}
		var exists bool
		err := a.DB.QueryRow(r, `SELECT EXISTS(
            SELECT 1 FROM verification v
            JOIN "user" u ON u.id = substring(v.identifier FROM $3::int)
            WHERE v.value=$1 AND v.identifier LIKE $2 AND v."expiresAt">now()
              AND u.native_role='OWNER' AND NOT u."emailVerified"
              AND NOT EXISTS (SELECT 1 FROM account a WHERE a."userId"=u.id AND a."providerId"='credential')
        )`, hashOpaqueToken(token), verifyEmailPrefix+"%", len(verifyEmailPrefix)+1).Scan(&exists)
		if err != nil {
			return failure(err)
		}
		if !exists {
			return authError(400, "INVALID_TOKEN", "Invalid or expired verification link")
		}
		if strings.Contains(r.Header.Get("Accept"), "text/html") {
			return web.Redirect("/auth/verify-email?token=" + url.QueryEscape(token))
		}
		return jsonResponse(Object{"valid": true})
	}
	if !validOrigin(r) {
		return problem(403, "Invalid origin")
	}
	var input struct {
		Token    string `json:"token"`
		Password string `json:"password"`
	}
	if r.JSONInto(&input) != nil {
		return authError(400, "VALIDATION_ERROR", "Invalid verification payload")
	}
	token := strings.TrimSpace(input.Token)
	if len(token) != 64 {
		return authError(400, "INVALID_TOKEN", "Invalid or expired verification link")
	}
	pwLen := textLength(input.Password)
	if pwLen < 8 {
		return authError(400, "PASSWORD_TOO_SHORT", "Password must be at least 8 characters")
	}
	if pwLen > 128 {
		return authError(400, "PASSWORD_TOO_LONG", "Password must be at most 128 characters")
	}
	digest := hashOpaqueToken(token)
	var candidateIdentifier string
	err := a.DB.QueryRow(r, `SELECT identifier FROM verification WHERE value=$1 AND identifier LIKE $2 AND "expiresAt">now()`,
		digest, verifyEmailPrefix+"%").Scan(&candidateIdentifier)
	if errors.Is(err, pgx.ErrNoRows) {
		return authError(400, "INVALID_TOKEN", "Invalid or expired verification link")
	}
	if err != nil {
		return failure(err)
	}
	userID := strings.TrimPrefix(candidateIdentifier, verifyEmailPrefix)
	hash, err := a.hash(r, input.Password)
	if err != nil {
		return failure(err)
	}
	var verified bool
	err = pgx.BeginFunc(r, a.DB, func(tx pgx.Tx) error {
		// Lock user before verification row to match issuance lock order; restrict first-password setup to pending owners with no credential.
		var role string
		var alreadyVerified, hasCredential bool
		if err := tx.QueryRow(r, `SELECT u.native_role, u."emailVerified",
            EXISTS(SELECT 1 FROM account a WHERE a."userId"=u.id AND a."providerId"='credential')
            FROM "user" u WHERE u.id=$1 FOR UPDATE OF u`, userID).Scan(&role, &alreadyVerified, &hasCredential); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return nil
			}
			return err
		}
		var deleted string
		err := tx.QueryRow(r, `DELETE FROM verification WHERE value=$1 AND identifier=$2 AND "expiresAt">now() RETURNING id`,
			digest, candidateIdentifier).Scan(&deleted)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if role != "OWNER" || alreadyVerified || hasCredential {
			return nil
		}
		if _, err := tx.Exec(r, `INSERT INTO account(id, "userId", "accountId", "providerId", password, "createdAt", "updatedAt")
            VALUES ($1, $2, $2, 'credential', $3, now(), now())`, ID(), userID, hash); err != nil {
			return err
		}
		uTag, err := tx.Exec(r, `UPDATE "user" SET "emailVerified"=true, "updatedAt"=now() WHERE id=$1 AND native_role='OWNER' AND NOT "emailVerified"`, userID)
		if err != nil {
			return err
		}
		verified = uTag.RowsAffected() == 1
		return nil
	})
	if err != nil {
		return failure(err)
	}
	if !verified {
		return authError(400, "INVALID_TOKEN", "Invalid or expired verification link")
	}
	return jsonResponse(Object{"status": true})
}

func RequestPasswordReset(r *web.Request) *web.Response {
	a := From(r)
	if !a.HostedMode {
		return AuthDisabled(r)
	}
	if !validOrigin(r) {
		return problem(403, "Invalid origin")
	}
	if err := a.Check(); err != nil {
		return failure(err)
	}
	var input struct {
		Email string `json:"email"`
	}
	if r.JSONInto(&input) != nil {
		return authError(400, "VALIDATION_ERROR", "Invalid request payload")
	}
	email, ok := normalizeEmail(input.Email)
	if !ok {
		return authError(400, "INVALID_EMAIL", "Invalid email")
	}
	var tokenToSend string
	err := pgx.BeginFunc(r, a.DB, func(tx pgx.Tx) error {
		var userID string
		err := tx.QueryRow(r, `SELECT u.id FROM "user" u JOIN account a ON a."userId"=u.id
            WHERE u.email=$1 AND a."providerId"='credential' AND a.password IS NOT NULL
            FOR UPDATE OF u LIMIT 1`, email).Scan(&userID)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		tokenToSend, err = a.replaceVerificationToken(r, tx, resetPasswordPrefix+userID, resetTokenTTL)
		return err
	})
	if err != nil {
		return failure(err)
	}
	if tokenToSend != "" {
		if err := a.sendPasswordResetMail(r, email, tokenToSend); err != nil {
			return failure(err)
		}
	}
	return jsonResponse(Object{"status": true})
}

func ResetPassword(r *web.Request) *web.Response {
	a := From(r)
	if !a.HostedMode {
		return AuthDisabled(r)
	}
	if !validOrigin(r) {
		return problem(403, "Invalid origin")
	}
	if err := a.Check(); err != nil {
		return failure(err)
	}
	var input struct {
		Token       string `json:"token"`
		NewPassword string `json:"newPassword"`
	}
	if r.JSONInto(&input) != nil {
		return authError(400, "VALIDATION_ERROR", "Invalid reset payload")
	}
	token := strings.TrimSpace(input.Token)
	if len(token) != 64 {
		return authError(400, "INVALID_TOKEN", "Invalid or expired reset link")
	}
	pwLen := textLength(input.NewPassword)
	if pwLen < 8 {
		return authError(400, "PASSWORD_TOO_SHORT", "Password must be at least 8 characters")
	}
	if pwLen > 128 {
		return authError(400, "PASSWORD_TOO_LONG", "Password must be at most 128 characters")
	}
	digest := hashOpaqueToken(token)
	// Reject invalid or expired reset tokens before running expensive scrypt hashing.
	var candidateIdentifier string
	err := a.DB.QueryRow(r, `SELECT identifier FROM verification WHERE value=$1 AND identifier LIKE $2 AND "expiresAt">now()`,
		digest, resetPasswordPrefix+"%").Scan(&candidateIdentifier)
	if errors.Is(err, pgx.ErrNoRows) {
		return authError(400, "INVALID_TOKEN", "Invalid or expired reset link")
	}
	if err != nil {
		return failure(err)
	}
	userID := strings.TrimPrefix(candidateIdentifier, resetPasswordPrefix)
	replacement, err := a.hash(r, input.NewPassword)
	if err != nil {
		return failure(err)
	}
	var updated bool
	err = pgx.BeginFunc(r, a.DB, func(tx pgx.Tx) error {
		// Lock user before verification and account rows to serialize with SignIn and issuance.
		var locked string
		if err := tx.QueryRow(r, `SELECT id FROM "user" WHERE id=$1 FOR UPDATE`, userID).Scan(&locked); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return nil
			}
			return err
		}
		var deleted string
		err := tx.QueryRow(r, `DELETE FROM verification WHERE value=$1 AND identifier=$2 AND "expiresAt">now() RETURNING id`,
			digest, candidateIdentifier).Scan(&deleted)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		tag, err := tx.Exec(r, `UPDATE account SET password=$2, "updatedAt"=now() WHERE "userId"=$1 AND "providerId"='credential'`, userID, replacement)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return nil
		}
		if _, err := tx.Exec(r, `UPDATE "user" SET "emailVerified"=true, "updatedAt"=now() WHERE id=$1`, userID); err != nil {
			return err
		}
		// Revoke all active sessions so compromised sessions cannot survive password recovery.
		if _, err := tx.Exec(r, `DELETE FROM session WHERE "userId"=$1`, userID); err != nil {
			return err
		}
		updated = true
		return nil
	})
	if err != nil {
		return failure(err)
	}
	if !updated {
		return authError(400, "INVALID_TOKEN", "Invalid or expired reset link")
	}
	return jsonResponse(Object{"status": true})
}
