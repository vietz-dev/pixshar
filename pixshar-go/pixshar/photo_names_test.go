package pixshar

import (
	"strings"
	"testing"
)

// Source: downloads must carry a readable name. It is guest input, so it must also stay one path segment.
func TestPhotoNameStaysReadableAndInsideItsFolder(t *testing.T) {
	for file, want := range map[string]string{
		"IMG_4821.HEIC":                "IMG_4821",
		"Müller & Jäger (12).jpeg":     "Müller & Jäger (12)",
		"Mu\u0308ller.png":             "Müller",
		"結婚式 💍.webp":                   "結婚式 💍",
		"Feier 24.12.2026":             "Feier 24.12.2026",
		"../../.ssh/authorized.jpg":    "_.._.ssh_authorized",
		`C:\Windows\a?b*c.png`:         "C__Windows_a_b_c",
		"holiday\u202egnp.exe\x00.jpg": "holiday_gnp.exe_",
		" .. .jpg":                     "photo",
		".heic":                        "photo",
		strings.Repeat("ü", 255):       strings.Repeat("ü", 90),
	} {
		if got := photoName(file); got != want {
			t.Errorf("photoName(%q) = %q, want %q", file, got, want)
		}
	}
}

// Source: originals must keep their real extension. Photos from before names were stored have only their key.
func TestOlderPhotosDownloadWithTheirKeyExtension(t *testing.T) {
	for key, want := range map[string]string{
		"album/p1/original.heic": "Anna-p1.heic",
		"album/p1/original.png":  "Anna-p1.png",
		"album/p1/original.html": "Anna-p1.jpg",
		"album/p1/original":      "Anna-p1.jpg",
	} {
		if got := photoFile("", "", "Anna-p1", key); got != want {
			t.Errorf("%s downloads as %q, want %q", key, got, want)
		}
	}
}
