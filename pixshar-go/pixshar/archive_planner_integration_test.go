package pixshar

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
)

func plannerPhotos(t *testing.T, f *photoRetryFixture, images [][]byte) []archivePhoto {
	t.Helper()
	photos := make([]archivePhoto, 0, len(images))
	for _, image := range images {
		id := ID()
		key := originalKey(f.event, id, "jpg")
		f.put(t, key, image)
		photos = append(photos, archivePhoto{ID: id, Source: key})
	}
	return photos
}

func checkPlan(t *testing.T, f *photoRetryFixture, photos []archivePhoto, counts ...int) []archivePlan {
	t.Helper()
	plans, err := f.app.planArchive(f.ctx, archiveJob{ID: ID(), Event: f.event}, f.event, photos)
	if err != nil {
		t.Fatal(err)
	}
	if len(plans) != len(counts) {
		t.Fatalf("got %d parts, want %d", len(plans), len(counts))
	}
	next := 0
	for i, plan := range plans {
		if len(plan.Photos) != counts[i] {
			t.Fatalf("part %d has %d photos, want %d", i, len(plan.Photos), counts[i])
		}
		for _, photo := range plan.Photos {
			if next >= len(photos) || photo.ID != photos[next].ID {
				t.Fatalf("part %d changed photo order or membership at %d", i, next)
			}
			next++
		}
	}
	if next != len(photos) {
		t.Fatalf("planned %d photos, want %d", next, len(photos))
	}
	return plans
}

func TestApprovedArchivePlannerEmpty(t *testing.T) {
	f := newPhotoRetryFixture(t)
	checkPlan(t, f, nil)
}

func TestApprovedArchivePlannerFitsOnePart(t *testing.T) {
	f := newPhotoRetryFixture(t)
	f.app.PartBytes = 2 << 30
	photos := plannerPhotos(t, f, [][]byte{f.original, f.original, f.original})
	checkPlan(t, f, photos, 3)
}

func TestApprovedArchivePlannerSplitsPhotos(t *testing.T) {
	f := newPhotoRetryFixture(t)
	f.app.PartBytes = 10 << 20
	photos := plannerPhotos(t, f, [][]byte{f.original, f.original, f.original, f.original, f.original})
	checkPlan(t, f, photos, 2, 2, 1)
}

func TestApprovedArchivePlannerKeepsOversizedPhotoSeparate(t *testing.T) {
	f := newPhotoRetryFixture(t)
	f.app.PartBytes = 4 << 20
	small, err := os.ReadFile(filepath.Join("testdata", "bell-48mp.jpg"))
	if err != nil {
		t.Fatal(err)
	}
	photos := plannerPhotos(t, f, [][]byte{small, f.original, small})
	checkPlan(t, f, photos, 1, 1, 1)
}

func TestApprovedArchivePlannerTwoGiBBoundary(t *testing.T) {
	f := newPhotoRetryFixture(t)
	f.app.PartBytes = 2 << 30
	photos := plannerPhotos(t, f, [][]byte{f.original})
	source := f.app.Bucket + "/" + photos[0].Source
	for i := 1; i < 2000; i++ {
		id := ID()
		key := originalKey(f.event, id, "jpg")
		_, err := f.app.S3.CopyObject(f.ctx, &s3.CopyObjectInput{Bucket: &f.app.Bucket, Key: &key, CopySource: aws.String(source)})
		if err != nil {
			t.Fatalf("copy real photo %d: %v", i, err)
		}
		photos = append(photos, archivePhoto{ID: id, Source: key})
	}
	plans := checkPlan(t, f, photos, 468, 468, 468, 468, 128)
	for i, plan := range plans {
		var archive bytes.Buffer
		if err := f.app.writeArchive(f.ctx, &archive, f.event, f.event, plan.Photos[:1]); err != nil {
			t.Fatalf("read photo in part %d: %v", i, err)
		}
		if int64(len(plan.Photos))*int64(archive.Len()) > 2<<30 {
			t.Fatalf("part %d exceeds the 2 GiB limit", i)
		}
	}
}

func TestApprovedArchivePlannerEstimateCoversZip(t *testing.T) {
	f := newPhotoRetryFixture(t)
	f.app.PartBytes = 2 << 30
	photos := plannerPhotos(t, f, [][]byte{f.original})
	plan := checkPlan(t, f, photos, 1)[0]
	var archive bytes.Buffer
	if err := f.app.writeArchive(f.ctx, &archive, f.event, f.event, plan.Photos); err != nil {
		t.Fatal(err)
	}
	if archive.Len() != 4579099 {
		t.Fatalf("ZIP size = %d, want 4579099 for the 60 MP fixture and its entry name", archive.Len())
	}
	if archive.Len() > 4579497 {
		t.Fatalf("planned estimate does not cover the %d-byte ZIP", archive.Len())
	}
}
