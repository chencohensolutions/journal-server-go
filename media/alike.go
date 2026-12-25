package media

import (
	"context"
	"image"
	_ "image/jpeg"
	"math"
	"os"
	"path/filepath"
)

// How alike a Talk preview and its original must be to be taken for one picture. They are already named as one by the
// message, or have one name and size; this only catches a wrong name, a crop or an edit.
const (
	alikeSide     = 48   // the grey square they are compared at
	alikePhotos   = 0.98 // the least correlation of two photos
	alikeVideos   = 0.95 // and of two videos' first frames, which are encoded harder
	alikeShape    = 0.02 // how far the width-to-height ratios may differ
	alikeDuration = 250  // ms two videos' lengths may differ
	alikeContrast = 4.0  // the least standard deviation: a plain frame (black, at a video's start) tells nothing
)

// Alike reports whether two photos, or two videos by their length and first frame, show the same picture. When it can't
// be told (a plain picture) it says no.
func (p *Previews) Alike(ctx context.Context, store *Store, a, b Item) (bool, error) {
	fa, fb := a.Sidecar.Facts, b.Sidecar.Facts
	if fa.Kind != fb.Kind || fa.Kind == KindAudio {
		return false, nil
	}
	least := alikePhotos
	if fa.Kind == KindVideo {
		least = alikeVideos
		if fa.DurationMs == nil || fb.DurationMs == nil {
			return false, nil
		}
		if d := *fa.DurationMs - *fb.DurationMs; d > alikeDuration || d < -alikeDuration {
			return false, nil
		}
	}
	pa, err := p.smallPicture(ctx, store, a)
	if err != nil {
		return false, err
	}
	pb, err := p.smallPicture(ctx, store, b)
	if err != nil {
		return false, err
	}
	shape := func(img image.Image) float64 { return float64(img.Bounds().Dx()) / float64(img.Bounds().Dy()) }
	if math.Abs(shape(pa)/shape(pb)-1) > alikeShape {
		return false, nil
	}
	return correlation(greySquare(pa), greySquare(pb)) >= least, nil
}

// smallPicture is a photo, or a video's first frame, upright and at most 512 on its longer side.
func (p *Previews) smallPicture(ctx context.Context, store *Store, item Item) (image.Image, error) {
	const side = 512
	if item.Sidecar.Facts.Kind != KindVideo {
		o, err := p.Open(ctx, store, item, side)
		if err != nil {
			return nil, err
		}
		defer o.Close()
		return o.Picture(PreviewSpec{Width: side, Height: side, Fit: "contain"})
	}
	work, err := os.MkdirTemp(filepath.Join(store.root, ".cache"), "alike-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(work)
	frame, err := p.poster(ctx, store, item, filepath.Join(store.root, filepath.FromSlash(item.Path)), work, true)
	if err != nil {
		return nil, err
	}
	f, err := os.Open(frame)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	img, _, err := image.Decode(f)
	return img, err
}

func greySquare(img image.Image) []float64 {
	small := resized(img, img.Bounds(), alikeSide, alikeSide)
	grey := make([]float64, 0, alikeSide*alikeSide)
	for i := 0; i < len(small.Pix); i += 4 {
		grey = append(grey, 0.299*float64(small.Pix[i])+0.587*float64(small.Pix[i+1])+0.114*float64(small.Pix[i+2]))
	}
	return grey
}

// correlation of two pictures, 1 for the same whatever their brightness and contrast; 0 when either is plain.
func correlation(a, b []float64) float64 {
	n := float64(len(a))
	var ma, mb float64
	for i := range a {
		ma += a[i] / n
		mb += b[i] / n
	}
	var ab, aa, bb float64
	for i := range a {
		da, db := a[i]-ma, b[i]-mb
		ab, aa, bb = ab+da*db, aa+da*da, bb+db*db
	}
	if math.Sqrt(aa/n) < alikeContrast || math.Sqrt(bb/n) < alikeContrast {
		return 0
	}
	return ab / math.Sqrt(aa*bb)
}
