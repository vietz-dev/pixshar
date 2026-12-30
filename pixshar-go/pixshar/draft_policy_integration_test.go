package pixshar

import (
	"encoding/base64"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	laravel "go.laravel.com"
	"go.laravel.com/config"
	"go.laravel.com/routing"
)

func TestRequestedDraftPolicyIsPrivateToInstallationAdministrators(t *testing.T) {
	a, ctx, _, _, admin, owner := pendingPurchaseFixture(t)
	a.HostedMode = true
	tokens := map[string]string{admin: ID(), owner: ID()}
	for user, token := range tokens {
		if _, err := a.DB.Exec(ctx, `INSERT INTO session(id,"userId",token,"expiresAt","updatedAt") VALUES($1,$2,$3,now()+interval '1 day',now())`, ID(), user, token); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() {
		if _, err := a.DB.Exec(ctx, `DELETE FROM session WHERE "userId"=ANY($1)`, []string{admin, owner}); err != nil {
			t.Error(err)
		}
	})
	env := config.ReadEnv(".").With(map[string]string{"APP_ENV": "testing", "DATABASE_URL": ""})
	application, err := laravel.New(laravel.Options{Env: env, Services: func(*config.Env, *laravel.App) any { return a }, Routes: laravel.Routes{API: func(r *routing.Router, _ *config.Config) {
		r.Get("/admin/draft-refund-policy", SuperAdmin(DraftRefundPolicy))
	}}})
	if err != nil {
		t.Fatal(err)
	}
	defer application.Close()
	server := httptest.NewServer(application)
	defer server.Close()
	_, port, err := net.SplitHostPort(server.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	get := func(user string) (*http.Response, map[string]string) {
		t.Helper()
		req, err := http.NewRequest(http.MethodGet, "http://pixshar-checkout.localhost:"+port+"/api/admin/draft-refund-policy", nil)
		if err != nil {
			t.Fatal(err)
		}
		if token := tokens[user]; token != "" {
			req.AddCookie(&http.Cookie{Name: a.identityName("session_token"), Value: token + "." + a.mac(token, base64.StdEncoding)})
		}
		response, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		var body map[string]string
		if err := json.NewDecoder(response.Body).Decode(&body); err != nil {
			t.Fatal(err)
		}
		return response, body
	}
	for user, expected := range map[string]int{"": http.StatusUnauthorized, owner: http.StatusForbidden} {
		response, body := get(user)
		if response.StatusCode != expected || body["policy"] != "" {
			t.Fatalf("non-administrator received status=%d policy=%q", response.StatusCode, body["policy"])
		}
	}
	response, body := get(admin)
	if response.StatusCode != http.StatusOK || response.Header.Get("Cache-Control") != "private, no-store" ||
		!strings.Contains(body["policy"], "NOT APPROVED — NOT FINAL — NOT FOR PUBLICATION") ||
		!strings.Contains(body["policy"], "Obtain German legal review") {
		t.Fatalf("administrator draft status=%d cache=%q body=%v", response.StatusCode, response.Header.Get("Cache-Control"), body)
	}
}
