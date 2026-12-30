package pixshar

import (
	"reflect"
	"testing"
)

func TestApprovedAlbumCatalogue(t *testing.T) {
	want := []AlbumOffer{
		{ID: "5gb-90d", Version: 1, Currency: "EUR", GrossCents: 2400, OriginalBytes: 5_000_000_000, TermDays: 90},
		{ID: "5gb-365d", Version: 1, Currency: "EUR", GrossCents: 3900, OriginalBytes: 5_000_000_000, TermDays: 365},
		{ID: "25gb-90d", Version: 1, Currency: "EUR", GrossCents: 4400, OriginalBytes: 25_000_000_000, TermDays: 90},
		{ID: "25gb-365d", Version: 1, Currency: "EUR", GrossCents: 7900, OriginalBytes: 25_000_000_000, TermDays: 365},
	}
	got := AlbumCatalogue()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("catalogue = %#v, want %#v", got, want)
	}
	got[0].GrossCents = 1
	if offer, ok := albumOffer("5gb-90d", 1); !ok || offer.GrossCents != 2400 {
		t.Fatalf("catalogue was modified by caller: %#v, %v", offer, ok)
	}
	if _, ok := albumOffer("5gb-90d", 2); ok {
		t.Fatal("an unlisted catalogue version was accepted")
	}
}
