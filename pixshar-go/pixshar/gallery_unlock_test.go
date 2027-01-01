package pixshar

import (
	"testing"
	"testing/synctest"
	"time"
)

func TestGalleryUnlockTotalLimitAcrossAlbums(t *testing.T) {
	// The shared-address unlock fix keeps a separate bound on password hashing.
	app := &App{limits: make(map[string]quota)}
	ctx := t.Context()
	const address = "192.0.2.10"
	for guest := range 120 {
		finish, _ := app.reserveGalleryGuess(ctx, "wedding", address)
		if finish == nil {
			t.Fatalf("guest %d hit the total limit early", guest+1)
		}
		finish(true)
	}
	if finish, _ := app.reserveGalleryGuess(ctx, "reception", address); finish != nil {
		finish(true)
		t.Fatal("an unlock in a second album escaped the address's total limit")
	}
}

func TestGalleryUnlockDoesNotRefundANewerWindow(t *testing.T) {
	// The shared-address unlock fix gives each minute its own wrong-password allowance.
	synctest.Test(t, func(t *testing.T) {
		app := &App{limits: make(map[string]quota)}
		reserve := func() func(bool) {
			finish, _ := app.reserveGalleryGuess(t.Context(), "wedding", "192.0.2.10")
			return finish
		}
		previous := reserve()
		if previous == nil {
			t.Fatal("first password check was denied")
		}
		time.Sleep(time.Minute)
		for guess := range 5 {
			finish := reserve()
			if finish == nil {
				t.Fatalf("guess %d was denied in the new window", guess+1)
			}
			finish(false)
		}
		previous(true)
		if finish := reserve(); finish != nil {
			finish(false)
			t.Fatal("a success from the previous window cleared a current wrong guess")
		}
	})
}
