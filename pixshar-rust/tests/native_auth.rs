use laravel::{db, testing::prelude::*};
use serde_json::Value;

const HASH: &str = concat!(
    "000102030405060708090a0b0c0d0e0f:",
    "a75a6aeadc754b368b013dd8080afe2e171912f6184a346b0b4a0fddbe54b4af0e",
    "0a550375dbf4de1d3d943885f1349f0599264e302eec9497eea195eb2f4a8e"
);

async fn seed_user(id: &str, email: &str) -> laravel::Result<()> {
    db::query!(
        r#"INSERT INTO "user" (id, name, email, "emailVerified", "createdAt","updatedAt")
        VALUES ({id}, 'Fixture Operator', {email}, true, timezone('UTC', now()), timezone('UTC', now()))"#
    )
    .insert()
    .await?;
    let account = format!("{id}-credential");
    db::query!(
        r#"INSERT INTO account (id, "userId", "providerId", "accountId", password,
        "accessToken", "refreshToken", "idToken", scope, "createdAt", "updatedAt")
        VALUES ({account}, {id}, 'credential', {id}, {HASH}, 'fixture-access',
        'fixture-refresh', 'fixture-id-token', 'profile,photos', timezone('UTC', now()), timezone('UTC', now()))"#
    )
    .insert()
    .await?;
    Ok(())
}

struct Session {
    token: String,
    cookie: String,
    session_header: String,
}

async fn login(app: &Application, email: &str, remember: Option<bool>) -> Session {
    let mut body = json!({ "email": email, "password": "fixture-password" });
    if let Some(remember) = remember {
        body["rememberMe"] = json!(remember);
    }
    let response = app.post("/api/auth/sign-in/email").json(body).await;
    response.assert_ok();
    let session_header = response.header("set-cookie").unwrap().to_owned();
    let cookie_name = session_header.split_once('=').unwrap().0;
    let cookie = format!("{cookie_name}={}", response.cookie(cookie_name).unwrap());
    Session {
        token: response.json()["token"].as_str().unwrap().to_owned(),
        cookie,
        session_header,
    }
}

#[laravel::test]
async fn remember_flag_controls_cookie_and_database_expiry(app: Application) -> laravel::Result<()> {
    seed_user("ttl-operator", "ttl@example.com").await?;
    for (remember, hours) in [(None, 168_i32), (Some(true), 168), (Some(false), 24)] {
        let session = login(&app, "ttl@example.com", remember).await;
        assert_eq!(session.session_header.contains("Max-Age=604800"), hours == 168);
        assert!(session.session_header.contains("HttpOnly"));
        assert!(session.session_header.contains("SameSite=Lax"));
        let token = &session.token;
        let lifetime = db::query!(
            r#"SELECT "expiresAt" - "createdAt" = make_interval(hours => {hours})
            FROM session WHERE token = {token}"#
        )
        .scalar::<bool>()
        .await?;
        assert_eq!(lifetime, Some(true));

        if hours == 24 {
            db::query!(
                r#"UPDATE session SET "createdAt" = timezone('UTC', now()) - interval '23 hours 59 minutes 50 seconds',
                "expiresAt" = timezone('UTC', now()) + interval '10 seconds' WHERE token = {token}"#
            )
            .update()
            .await?;
            // Supplying only the signed token must not upgrade a nonpersistent session.
            let before = app.get("/api/auth/get-session").header("Cookie", &session.cookie).await;
            before.assert_ok().assert_json_path("session.token", token);
            assert!(before.header("set-cookie").is_none());
            db::query!(
                r#"UPDATE session SET "expiresAt" = timezone('UTC', now()) - interval '1 second'
                WHERE token = {token}"#
            )
            .update()
            .await?;
            let expired = app.get("/api/auth/get-session").header("Cookie", &session.cookie).await;
            expired.assert_ok();
            assert_eq!(expired.json(), Value::Null);
            app.get("/api/auth/list-accounts")
                .header("Cookie", &session.cookie)
                .await
                .assert_status(401);
        }
    }
    Ok(())
}

#[laravel::test]
async fn lists_scope_to_owner_and_revocation_uses_valid_session(app: Application) -> laravel::Result<()> {
    seed_user("first-owner", "first@example.com").await?;
    seed_user("other-owner", "other@example.com").await?;
    let first = login(&app, "first@example.com", None).await;
    let second = login(&app, "first@example.com", Some(false)).await;
    let other = login(&app, "other@example.com", None).await;
    db::query!(
        r#"INSERT INTO session (id, "userId", token, "createdAt", "updatedAt", "expiresAt")
        VALUES ('expired-session', 'first-owner', 'expired-token',
        timezone('UTC', now()), timezone('UTC', now()), timezone('UTC', now()) - interval '1 second')"#
    )
    .insert()
    .await?;
    for path in ["/api/auth/list-sessions", "/api/auth/list-accounts"] {
        app.get(path)
            .await
            .assert_status(401)
            .assert_json_path("code", "UNAUTHORIZED");
    }
    let sessions = app.get("/api/auth/list-sessions").header("Cookie", &first.cookie).await;
    sessions.assert_ok().assert_header("cache-control", "private, no-store");
    let payload = sessions.json();
    let sessions = payload.as_array().unwrap();
    assert_eq!(sessions.len(), 2);
    assert!(sessions.iter().all(|session| session["userId"] == "first-owner"));
    assert!(sessions.iter().any(|session| session["token"] == second.token));

    let accounts = app.get("/api/auth/list-accounts").header("Cookie", &first.cookie).await;
    accounts.assert_ok().assert_header("cache-control", "private, no-store");
    let payload = accounts.json();
    let account = &payload.as_array().unwrap()[0];
    assert_eq!(account["id"], "first-owner-credential");
    assert_eq!(account["scopes"], json!(["profile", "photos"]));
    for field in [
        "password",
        "accessToken",
        "refreshToken",
        "idToken",
        "accessTokenExpiresAt",
        "refreshTokenExpiresAt",
    ] {
        assert!(account.get(field).is_none());
    }
    app.post("/api/auth/revoke-session")
        .header("Cookie", &first.cookie)
        .json(json!({ "token": other.token }))
        .await
        .assert_ok()
        .assert_json_path("status", true);
    app.get("/api/auth/list-accounts")
        .header("Cookie", &other.cookie)
        .await
        .assert_ok();
    app.post("/api/auth/revoke-session")
        .header("Cookie", &first.cookie)
        .json(json!({ "token": second.token }))
        .await
        .assert_ok();
    app.get("/api/auth/list-accounts")
        .header("Cookie", &second.cookie)
        .await
        .assert_status(401);

    let token = &first.token;
    db::query!(
        r#"UPDATE session SET "createdAt" = timezone('UTC', now()) - interval '25 hours'
        WHERE token = {token}"#
    )
    .update()
    .await?;
    app.get("/api/auth/list-sessions")
        .header("Cookie", &first.cookie)
        .await
        .assert_status(403)
        .assert_json_path("code", "SESSION_NOT_FRESH");
    app.get("/api/auth/list-accounts")
        .header("Cookie", &first.cookie)
        .await
        .assert_ok();
    Ok(())
}

#[laravel::test]
async fn supports_effective_profile_and_password_controls(app: Application) -> laravel::Result<()> {
    seed_user("profile-owner", "profile@example.com").await?;
    let admin = login(&app, "profile@example.com", None).await;
    let other = login(&app, "profile@example.com", None).await;
    app.post("/api/auth/update-user")
        .header("Cookie", &admin.cookie)
        .json(json!({ "name": "New fixture name", "image": null }))
        .await
        .assert_ok()
        .assert_json_path("status", true);
    app.get("/api/auth/get-session")
        .header("Cookie", &admin.cookie)
        .await
        .assert_ok()
        .assert_json_path("user.name", "New fixture name");
    app.post("/api/auth/verify-password")
        .header("Cookie", &admin.cookie)
        .json(json!({ "password": "fixture-password" }))
        .await
        .assert_ok();
    app.post("/api/auth/unlink-account")
        .header("Cookie", &admin.cookie)
        .json(json!({ "providerId": "credential" }))
        .await
        .assert_status(400)
        .assert_json_path("code", "FAILED_TO_UNLINK_LAST_ACCOUNT");

    let rotation = app
        .post("/api/auth/change-password")
        .header("Cookie", &admin.cookie)
        .json(
            json!({ "currentPassword": "fixture-password", "newPassword": "different-fixture-password",
            "revokeOtherSessions": true }),
        )
        .await;
    rotation.assert_ok();
    assert!(rotation.json()["token"].is_string());
    app.get("/api/auth/list-accounts")
        .header("Cookie", &other.cookie)
        .await
        .assert_status(401);
    app.get("/api/auth/list-accounts")
        .header("Cookie", &admin.cookie)
        .await
        .assert_status(401);
    app.post("/api/auth/sign-in/email")
        .json(json!({ "email": "profile@example.com", "password": "different-fixture-password" }))
        .await
        .assert_ok();
    Ok(())
}
