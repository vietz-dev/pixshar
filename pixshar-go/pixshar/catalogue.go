package pixshar

// AlbumOffer is a server-owned, versioned price in euro cents for original bytes.
type AlbumOffer struct {
	ID            string `json:"id"`
	Version       int    `json:"version"`
	Currency      string `json:"currency"`
	GrossCents    int    `json:"grossCents"`
	OriginalBytes int64  `json:"originalBytes"`
	TermDays      int    `json:"termDays"`
}

// AlbumCatalogue returns a copy so callers cannot change the purchase terms.
func AlbumCatalogue() []AlbumOffer {
	return []AlbumOffer{
		{ID: "5gb-90d", Version: 1, Currency: "EUR", GrossCents: 2400, OriginalBytes: 5_000_000_000, TermDays: 90},
		{ID: "5gb-365d", Version: 1, Currency: "EUR", GrossCents: 3900, OriginalBytes: 5_000_000_000, TermDays: 365},
		{ID: "25gb-90d", Version: 1, Currency: "EUR", GrossCents: 4400, OriginalBytes: 25_000_000_000, TermDays: 90},
		{ID: "25gb-365d", Version: 1, Currency: "EUR", GrossCents: 7900, OriginalBytes: 25_000_000_000, TermDays: 365},
	}
}

func albumOffer(id string, version int) (AlbumOffer, bool) {
	for _, offer := range AlbumCatalogue() {
		if offer.ID == id && offer.Version == version {
			return offer, true
		}
	}
	return AlbumOffer{}, false
}
