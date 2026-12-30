package pixshar

import (
	"fmt"
	"slices"
	"testing"
)

// Source: a guest can unlock again for a fresh allowance, so the album needs a ceiling of its own.
func TestGuestUploadStartsStopAtTheAlbumCeiling(t *testing.T) {
	app := &App{limits: make(map[string]quota)}
	var granted []int
	for session := range 12 {
		starts := 0
		for range 60 {
			if app.takeUploadStart("GUEST", "party", fmt.Sprint("session-", session)) {
				starts++
			}
		}
		granted = append(granted, starts)
	}
	// Ten starts per session are refused; had they counted, the ceiling would come before the tenth session.
	if want := []int{50, 50, 50, 50, 50, 50, 50, 50, 50, 50, 0, 0}; !slices.Equal(granted, want) {
		t.Fatalf("starts granted per session = %v, want %v", granted, want)
	}
	if !app.takeUploadStart("GUEST", "other-party", "session-0") {
		t.Fatal("a full album stopped uploads to another album")
	}
}
