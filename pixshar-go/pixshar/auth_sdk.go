package pixshar

import (
	"encoding/base64"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"go.laravel.com/web"
)

func sdkSession(r *web.Request, fresh bool) (adminSession, *web.Response) {
	if !validOrigin(r) {
		return adminSession{}, problem(403, "Invalid origin")
	}
	skip := r.URL.Query().Get("disableRefresh") != "" && !r.Is("api/auth/account-info")
	session, err := From(r).loadAdmin(r, skip)
	if errors.Is(err, pgx.ErrNoRows) {
		return session, authError(401, "UNAUTHORIZED", "Unauthorized")
	}
	if err != nil {
		return session, failure(err)
	}
	if fresh && !session.Fresh {
		return session, authError(403, "SESSION_NOT_FRESH", "Session is not fresh")
	}
	return session, nil
}

func sdkSuccess() *web.Response { return jsonResponse(Object{"status": true}) }

type authField struct {
	name, kind string
	optional   bool
}

func authInput(r *web.Request, fields ...authField) (Object, *web.Response) {
	if !r.IsJSON() {
		return nil, authError(415, "UNSUPPORTED_MEDIA_TYPE", fmt.Sprintf("Content-Type %q is not allowed. Allowed types: application/json", r.Header.Get("Content-Type")))
	}
	var body Object
	if r.JSONInto(&body) != nil || body == nil {
		return nil, authError(400, "VALIDATION_ERROR", "Body must be an object")
	}
	for _, field := range fields {
		value, exists := body[field.name]
		if !exists && field.optional {
			continue
		}
		received := "undefined"
		switch value.(type) {
		case string:
			received = "string"
		case bool:
			received = "boolean"
		case float64:
			received = "number"
		case []any:
			received = "array"
		case map[string]any:
			received = "object"
		case nil:
			if exists {
				received = "null"
			}
		default:
			received = "number"
		}
		if received != field.kind {
			return nil, authError(400, "VALIDATION_ERROR", fmt.Sprintf("[body.%s] Invalid input: expected %s, received %s", field.name, field.kind, received))
		}
	}
	return body, nil
}

func ListSessions(r *web.Request) *web.Response {
	admin, response := sdkSession(r, true)
	if response != nil {
		return response
	}
	sessions, err := objects(r, `SELECT `+sessionJSON+` FROM session s WHERE "userId"=$1 AND "expiresAt">now() ORDER BY "createdAt",id`, admin.ID)
	if err != nil {
		return failure(err)
	}
	return jsonResponse(sessions)
}

func RevokeSession(mode string) web.Handler {
	return func(r *web.Request) *web.Response {
		var token string
		if mode == "single" {
			input, response := authInput(r, authField{"token", "string", false})
			if response != nil {
				return response
			}
			token = input["token"].(string)
		}
		admin, response := sdkSession(r, false)
		if response != nil {
			return response
		}
		query := `DELETE FROM session WHERE "userId"=$1`
		args := []any{admin.ID}
		switch mode {
		case "single":
			query += " AND token=$2"
			args = append(args, token)
		case "others":
			query += ` AND token<>$2 AND "expiresAt">now()`
			args = append(args, admin.Token)
		}
		if _, err := From(r).DB.Exec(r, query, args...); err != nil {
			return failure(err)
		}
		return sdkSuccess()
	}
}

func UpdateSession(r *web.Request) *web.Response {
	if _, response := sdkSession(r, false); response != nil {
		return response
	}
	return jsonResponse(Object{"message": "No fields to update"}).WithStatus(400)
}

func PostSession(*web.Request) *web.Response {
	return authError(405, "METHOD_NOT_ALLOWED_DEFER_SESSION_REQUIRED", "POST method requires deferSessionRefresh to be enabled in session config")
}

func ListAccounts(r *web.Request) *web.Response {
	admin, response := sdkSession(r, false)
	if response != nil {
		return response
	}
	accounts, err := objects(r, `SELECT jsonb_build_object('id',id,'accountId',"accountId",'providerId',"providerId",'userId',"userId",
        'createdAt',to_char("createdAt",'YYYY-MM-DD"T"HH24:MI:SS.MS"Z"'),'updatedAt',to_char("updatedAt",'YYYY-MM-DD"T"HH24:MI:SS.MS"Z"'),
        'scopes',CASE WHEN scope IS NULL THEN '[]'::jsonb WHEN scope='' THEN '[""]'::jsonb ELSE to_jsonb(string_to_array(scope,',')) END)
        FROM account WHERE "userId"=$1 ORDER BY "createdAt",id`, admin.ID)
	if err != nil {
		return failure(err)
	}
	return jsonResponse(accounts)
}

func AccountInfo(r *web.Request) *web.Response {
	admin, response := sdkSession(r, false)
	if response != nil {
		return response
	}
	query := r.URL.Query()
	var count int
	err := From(r).DB.QueryRow(r, `SELECT count(*) FROM account WHERE "userId"=$1 AND "accountId"=$2 AND ($3='' OR "providerId"=$3)`,
		admin.ID, query.Get("accountId"), query.Get("providerId")).Scan(&count)
	if err != nil {
		return failure(err)
	}
	switch count {
	case 0:
		return authError(400, "ACCOUNT_NOT_FOUND", "Account not found")
	case 1:
		return authError(400, "PROVIDER_NOT_CONFIGURED", "Account is not associated with a configured social provider.")
	default:
		return authError(400, "AMBIGUOUS_ACCOUNT", "Multiple accounts share this account ID. Pass a providerId to disambiguate.")
	}
}

func UnlinkAccount(r *web.Request) *web.Response {
	admin, response := sdkSession(r, true)
	if response != nil {
		return response
	}
	var input struct {
		Provider string  `json:"providerId"`
		Account  *string `json:"accountId"`
	}
	if r.JSONInto(&input) != nil || input.Provider == "" {
		return authError(400, "VALIDATION_ERROR", "Provider is required")
	}
	response = sdkSuccess()
	err := pgx.BeginFunc(r, From(r).DB, func(tx pgx.Tx) error {
		var id string
		if err := tx.QueryRow(r, `SELECT id FROM "user" WHERE id=$1 FOR UPDATE`, admin.ID).Scan(&id); err != nil {
			return err
		}
		var count int
		if err := tx.QueryRow(r, `SELECT count(*) FROM account WHERE "userId"=$1`, admin.ID).Scan(&count); err != nil {
			return err
		}
		if count == 1 {
			response = authError(400, "FAILED_TO_UNLINK_LAST_ACCOUNT", "You can't unlink your last account")
			return nil
		}
		tag, err := tx.Exec(r, `DELETE FROM account WHERE id=(SELECT id FROM account WHERE "userId"=$1 AND "providerId"=$2
          AND ($3::text IS NULL OR "accountId"=$3) ORDER BY "createdAt",id LIMIT 1)`, admin.ID, input.Provider, input.Account)
		if tag.RowsAffected() == 0 {
			response = authError(400, "ACCOUNT_NOT_FOUND", "Account not found")
		}
		return err
	})
	if err != nil {
		return failure(err)
	}
	return response
}

func UpdateProfile(r *web.Request) *web.Response {
	admin, response := sdkSession(r, false)
	if response != nil {
		return response
	}
	var input Object
	if r.JSONInto(&input) != nil || input == nil {
		return authError(400, "BODY_MUST_BE_AN_OBJECT", "Body must be an object")
	}
	if email := input["email"]; email != nil && email != "" {
		return authError(400, "EMAIL_CAN_NOT_BE_UPDATED", "Email can not be updated")
	}
	name, hasName := input["name"]
	image, hasImage := input["image"]
	if !hasName && !hasImage {
		return jsonResponse(Object{"message": "No fields to update"}).WithStatus(400)
	}
	_, nameValid := name.(string)
	_, imageValid := image.(string)
	if (hasName && !nameValid) || (image != nil && !imageValid) {
		return authError(400, "VALIDATION_ERROR", "Invalid profile fields")
	}
	a := From(r)
	_, err := a.DB.Exec(r, `UPDATE "user" SET name=coalesce($2,name),image=CASE WHEN $3 THEN $4 ELSE image END,"updatedAt"=now() WHERE id=$1`,
		admin.ID, name, hasImage, image)
	if err != nil {
		return failure(err)
	}
	if admin.Short || a.readToken(r, "dont_remember") == "true" {
		response = a.withIdentity(sdkSuccess(), admin.Token, 0)
		response.WithCookie(a.cookie(a.identityName("dont_remember"), "true."+a.mac("true", base64.StdEncoding), 0))
	} else {
		response = a.withIdentity(sdkSuccess(), admin.Token, week)
	}
	return a.clearCache(r, response)
}

func PasswordOperation(change bool) web.Handler {
	return func(r *web.Request) *web.Response {
		fields := []authField{{"password", "string", false}}
		if change {
			fields = []authField{{"newPassword", "string", false}, {"currentPassword", "string", false}, {"revokeOtherSessions", "boolean", true}}
		}
		data, response := authInput(r, fields...)
		if response != nil {
			return response
		}
		admin, response := sdkSession(r, false)
		if response != nil {
			return response
		}
		a := From(r)
		password, _ := data["password"].(string)
		if change {
			password = data["currentPassword"].(string)
			length := textLength(data["newPassword"].(string))
			if length < 8 {
				return authError(400, "PASSWORD_TOO_SHORT", "Password too short")
			}
			if length > 128 {
				return authError(400, "PASSWORD_TOO_LONG", "Password too long")
			}
		}
		var account, hash string
		err := a.DB.QueryRow(r, `SELECT id,password FROM account WHERE "userId"=$1 AND "providerId"='credential' AND password IS NOT NULL
            ORDER BY "createdAt",id LIMIT 1`, admin.ID).Scan(&account, &hash)
		if errors.Is(err, pgx.ErrNoRows) {
			if change {
				return authError(400, "CREDENTIAL_ACCOUNT_NOT_FOUND", "Credential account not found")
			}
			return authError(400, "INVALID_PASSWORD", "Invalid password")
		}
		if err != nil {
			return failure(err)
		}
		if len(password) > 1024 || !a.verify(r, password, hash) {
			return authError(400, "INVALID_PASSWORD", "Invalid password")
		}
		if !change {
			return sdkSuccess()
		}
		replacement, err := a.hash(r, data["newPassword"].(string))
		if err != nil {
			return failure(err)
		}
		var token *string
		err = pgx.BeginFunc(r, a.DB, func(tx pgx.Tx) error {
			// Lock user before account and session rows to match SignIn and ResetPassword lock order.
			var locked string
			if err := tx.QueryRow(r, `SELECT id FROM "user" WHERE id=$1 FOR UPDATE`, admin.ID).Scan(&locked); err != nil {
				return err
			}
			tag, err := tx.Exec(r, `UPDATE account SET password=$3,"updatedAt"=now() WHERE id=$1 AND password=$2`, account, hash, replacement)
			if err != nil {
				return err
			}
			if tag.RowsAffected() != 1 {
				return pgx.ErrNoRows
			}
			if data["revokeOtherSessions"] != true {
				return nil
			}
			if _, err := tx.Exec(r, `DELETE FROM session WHERE "userId"=$1`, admin.ID); err != nil {
				return err
			}
			created, err := a.issueSession(r, tx, admin.ID, week*time.Second)
			token = &created
			return err
		})
		if errors.Is(err, pgx.ErrNoRows) {
			return authError(400, "INVALID_PASSWORD", "Invalid password")
		}
		if err != nil {
			return failure(err)
		}
		response = jsonResponse(Object{"token": token, "user": admin.User})
		if token != nil {
			age := week
			if a.readToken(r, "dont_remember") == "true" {
				age = 0
			}
			a.withIdentity(response, *token, age)
		}
		return response
	}
}

func AuthOK(*web.Request) *web.Response { return jsonResponse(Object{"ok": true}) }

func AuthErrorPage(*web.Request) *web.Response {
	return web.HTML(`<!doctype html><html lang="en"><title>Authentication error</title><h1>Authentication error</h1></html>`).WithHeader("Cache-Control", "no-store")
}

func AuthDisabled(r *web.Request) *web.Response {
	path := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/auth/"), "/")
	switch path {
	case "change-email", "delete-user", "link-social", "get-access-token", "refresh-token":
		if _, response := sdkSession(r, false); response != nil {
			return response
		}
	}
	switch path {
	case "change-email":
		return authError(400, "CHANGE_EMAIL_DISABLED", "Change email is disabled")
	case "send-verification-email":
		return authError(400, "VERIFICATION_EMAIL_NOT_ENABLED", "Verification email isn't enabled")
	case "request-password-reset":
		return authError(400, "RESET_PASSWORD_DISABLED", "Reset password isn't enabled")
	case "reset-password":
		return authError(400, "INVALID_TOKEN", "Invalid token")
	case "verify-email":
		return authError(401, "INVALID_TOKEN", "Invalid token")
	case "sign-in/social", "link-social":
		return authError(404, "PROVIDER_NOT_FOUND", "Provider not found")
	case "delete-user/callback":
		return authError(404, "NOT_FOUND", "Not found")
	case "get-access-token", "refresh-token":
		var input struct {
			Provider string `json:"providerId"`
		}
		if r.JSONInto(&input) != nil || input.Provider == "" {
			return authError(400, "VALIDATION_ERROR", "Provider is required")
		}
		return authError(400, "PROVIDER_NOT_SUPPORTED", "Provider "+input.Provider+" is not supported.")
	default:
		return web.NoContent().WithStatus(404)
	}
}

func AuthProviderCallback(r *web.Request) *web.Response {
	return web.Redirect(From(r).Origin + "/api/auth/error?error=state_not_found")
}

func AuthResetCallback(r *web.Request) *web.Response {
	a := From(r)
	callback := r.URL.Query().Get("callbackURL")
	if callback == "" {
		return authError(400, "VALIDATION_ERROR", "Callback URL is required")
	}
	if !a.validCallback(callback) {
		return authError(403, "INVALID_CALLBACK_URL", "Invalid callbackURL")
	}
	base, err := url.Parse(a.Origin)
	if err != nil {
		return failure(err)
	}
	target, err := base.Parse(callback)
	if err != nil {
		return authError(400, "INVALID_CALLBACK_URL", "Invalid callbackURL")
	}
	query := target.Query()
	query.Add("error", "INVALID_TOKEN")
	target.RawQuery = query.Encode()
	return web.Redirect(target.String())
}
