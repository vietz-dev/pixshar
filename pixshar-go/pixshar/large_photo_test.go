package pixshar

import (
	"context"
	"image/jpeg"
	"os"
	"path/filepath"
	"testing"
)

func TestApprovedLargePhotosProduceDisplayAndThumbnail(t *testing.T) {
	tool := os.Getenv("PIXSHAR_TEST_MAGICK")
	if tool == "" {
		t.Skip("requires an ImageMagick runtime")
	}
	app := &App{Tool: tool}
	for _, fixture := range []struct {
		name                        string
		displayWidth, displayHeight int
		thumbWidth, thumbHeight     int
	}{
		{"bell-48mp.jpg", 1920, 1210, 400, 252},
		{"bell-60mp.jpg", 1920, 1280, 400, 267},
	} {
		t.Run(fixture.name, func(t *testing.T) {
			t.Parallel()
			input := filepath.Join("testdata", fixture.name)
			kind, err := app.inspectPhoto(context.Background(), input)
			if err != nil || kind != "jpg" {
				t.Fatalf("inspect real photo: kind %q, error %v", kind, err)
			}
			variants, err := app.renderVariants(context.Background(), kind+":"+input, t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			for _, output := range []struct {
				path          string
				width, height int
			}{
				{variants.Display, fixture.displayWidth, fixture.displayHeight},
				{variants.Thumb, fixture.thumbWidth, fixture.thumbHeight},
			} {
				f, err := os.Open(output.path)
				if err != nil {
					t.Fatal(err)
				}
				config, err := jpeg.DecodeConfig(f)
				_ = f.Close()
				if err != nil || config.Width != output.width || config.Height != output.height {
					t.Fatalf("variant %s: got %dx%d, want %dx%d, error %v", output.path, config.Width, config.Height, output.width, output.height, err)
				}
			}
		})
	}
}
