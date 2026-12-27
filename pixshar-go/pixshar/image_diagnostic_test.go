package pixshar

import (
	"context"
	"errors"
	"os"
	"testing"
)

func TestImageDiagnosticRequiresEvidenceOfPNGShortRead(t *testing.T) {
	const warning = "convert: Expected 8192 bytes; found 6282 bytes `payload.png' @ warning/png.c/MagickPNGWarningHandler/1527.\n"
	const failure = "convert: Read Exception `payload.png' @ error/png.c/MagickPNGErrorHandler/1493.\n"

	// ImageMagick 7.1.1-43 emitted both lines while rendering the truncated photo.
	if d := (imageDiagnostic{data: []byte(warning + failure)}); !d.pngShortRead() {
		t.Fatal("the decoder's short read and exception should establish truncation")
	}
	if d := (imageDiagnostic{data: []byte(failure)}); d.pngShortRead() {
		t.Fatal("a read exception alone does not establish truncation")
	}
}

func TestConfirmPhotoTruncationKeepsCompleteHEICRetryable(t *testing.T) {
	const photo = "testdata/bell-100px.heic"
	if _, err := os.Stat(photo); err != nil {
		t.Fatal(err)
	}
	err := confirmPhotoTruncation(errNoDecodedImage, "heic", photo)
	if err != errNoDecodedImage {
		t.Fatalf("complete HEIC with a generic decoder failure returned %v, want the original retryable error", err)
	}
}

func TestImageCommandKeepsUnprovenFailuresRetryable(t *testing.T) {
	tool := os.Getenv("PIXSHAR_TEST_MAGICK")
	if tool == "" {
		t.Skip("requires an ImageMagick runtime")
	}
	app := App{Tool: tool}
	const photo = "jpg:testdata/bell-48mp.jpg"
	for _, tc := range []struct {
		name string
		args []string
	}{
		{"no output image", []string{"-ping", photo, "-delete", "0", "info:"}},
		{"pixel cache exhausted", []string{"-limit", "memory", "0", "-limit", "map", "0", "-limit", "disk", "0", photo, "null:"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := app.imageCommand(context.Background(), tc.args...)
			if err == nil || errors.Is(err, invalidImage) {
				t.Fatalf("conversion error = %v, want a retryable failure", err)
			}
		})
	}
}
