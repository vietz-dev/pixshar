package routes

import (
	"go.laravel.com/config"
	"go.laravel.com/routing"
	"go.laravel.com/web"
	"pixshar-go/pixshar"
)

func API(r *routing.Router, _ *config.Config) {
	r.Get("/health", pixshar.Health)
	r.Post("/auth/sign-in/email", pixshar.SignIn)
	r.Get("/auth/get-session", pixshar.GetSession)
	r.Post("/auth/sign-out", pixshar.SignOut)
	r.Post("/auth/sign-up/email", pixshar.SignUpDisabled)
	r.Post("/auth/get-session", pixshar.PostSession)
	r.Get("/auth/list-sessions", pixshar.ListSessions)
	r.Post("/auth/revoke-session", pixshar.RevokeSession("single"))
	r.Post("/auth/revoke-sessions", pixshar.RevokeSession("all"))
	r.Post("/auth/revoke-other-sessions", pixshar.RevokeSession("others"))
	r.Post("/auth/update-session", pixshar.UpdateSession)
	r.Get("/auth/list-accounts", pixshar.ListAccounts)
	r.Get("/auth/account-info", pixshar.AccountInfo)
	r.Post("/auth/unlink-account", pixshar.UnlinkAccount)
	r.Post("/auth/update-user", pixshar.UpdateProfile)
	r.Post("/auth/verify-password", pixshar.PasswordOperation(false))
	r.Post("/auth/change-password", pixshar.PasswordOperation(true))
	r.Get("/auth/ok", pixshar.AuthOK)
	r.Get("/auth/error", pixshar.AuthErrorPage)
	r.Get("/auth/reset-password/{token}", pixshar.AuthResetCallback)
	r.Get("/auth/callback/{provider}", pixshar.AuthProviderCallback)
	r.Post("/auth/callback/{provider}", pixshar.AuthProviderCallback)
	for _, path := range []string{"change-email", "delete-user", "link-social", "get-access-token", "refresh-token", "send-verification-email",
		"request-password-reset", "reset-password", "sign-in/social", "set-password"} {
		r.Post("/auth/"+path, pixshar.AuthDisabled)
	}
	r.Get("/auth/verify-email", pixshar.AuthDisabled)
	r.Get("/auth/delete-user/callback", pixshar.AuthDisabled)
	r.Get("/events", pixshar.Admin(pixshar.Events))
	r.Post("/events", pixshar.Admin(pixshar.CreateEvent))
	r.Get("/events/{id}", pixshar.Owner(pixshar.EventDetail))
	r.Delete("/events/{id}", pixshar.Owner(pixshar.DeleteEvent))
	r.Patch("/events/{id}/password", pixshar.Owner(pixshar.ChangeGalleryPassword))
	r.Get("/gallery/{slug}/info", pixshar.GalleryInfo)
	r.Post("/gallery/{slug}/unlock", pixshar.Unlock)
	r.Get("/gallery/{slug}", pixshar.Guest(pixshar.Gallery))
	r.Post("/upload/events/{id}/photos/init", pixshar.Owner(pixshar.InitUpload("ADMIN"))).Limits(web.Limits{Body: 320 << 10, Fields: 1600})
	r.Post("/upload/events/{id}/photos/complete", pixshar.Owner(pixshar.CompleteUpload("ADMIN")))
	r.Get("/upload/events/{id}/photos/status", pixshar.OwnerHidden(pixshar.PhotoStatus))
	r.Post("/gallery/{slug}/upload/init", pixshar.Guest(pixshar.InitUpload("GUEST"))).Limits(web.Limits{Body: 320 << 10, Fields: 1600})
	r.Post("/gallery/{slug}/upload/complete", pixshar.Guest(pixshar.CompleteUpload("GUEST")))
	r.Get("/events/{id}/photos/{photo}/download", pixshar.Owner(pixshar.PhotoDownload))
	r.Get("/gallery/{slug}/photos/{photo}/download", pixshar.Guest(pixshar.PhotoDownload))
	r.Get("/gallery/{slug}/photos/stream", pixshar.Guest(pixshar.PhotoStream)).Timeout(0)
	r.Get("/upload/events/{id}/photos/status/stream", pixshar.Owner(pixshar.PhotoStream)).Timeout(0)
	r.Patch("/events/{id}/photos", pixshar.Owner(pixshar.PhotoCredit))
	r.Delete("/events/{id}/photos", pixshar.Owner(pixshar.DeletePhotos))
	r.Delete("/events/{id}/photos/{photo}", pixshar.Owner(pixshar.DeletePhotos))
	r.Post("/events/{id}/photos/retry", pixshar.Owner(pixshar.RetryPhotos))
	r.Get("/events/{id}/download/status", pixshar.Owner(pixshar.ArchiveStatus))
	r.Get("/events/{id}/download/status/stream", pixshar.Owner(pixshar.ArchiveStream)).Timeout(0)
	r.Post("/events/{id}/download/build-now", pixshar.Owner(pixshar.QueueArchives(false)))
	r.Post("/events/{id}/download/rebuild-all", pixshar.Owner(pixshar.QueueArchives(true)))
	r.Post("/events/{id}/download/cancel", pixshar.Owner(pixshar.CancelArchives))
	r.Get("/gallery/{slug}/download", pixshar.Guest(pixshar.GuestArchives))
	r.Get("/gallery/{slug}/download/stream", pixshar.Guest(pixshar.ArchiveStream)).Timeout(0)
	r.Get("/admin/backfill/status", pixshar.Admin(pixshar.BackfillStatus))
	r.Post("/admin/backfill/start", pixshar.Admin(pixshar.Backfill)).Timeout(0)
}
