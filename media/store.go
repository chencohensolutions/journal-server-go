package media

import (
	"context"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"sync/atomic"
	"time"
)

// Store is one user's data folder:
//
//	media/2026/2026-10/IMG_1234.HEIC        the original, never modified
//	media/2026/2026-10/IMG_1234.HEIC.json   its sidecar
//	.cache/uploads/<sha256>.partial         an upload in progress, with <sha256>.json beside it
type Store struct {
	root string
	now  func() time.Time
	// Signs the feed's cursors once SignCursors was called (feed.go); nil: cursors are not signed.
	cursorKey []byte

	mu    sync.RWMutex
	items map[string]*Item // by sha256
	// The sha256 of each WAV kept as FLAC (Facts.EncodedFrom), to its FLAC's: a WAV is only ever answered as its FLAC.
	encoded map[string]string
	// The files whose place another took (Talk.Replaced), and photos without their location (Facts.WithoutLocation), to
	// the file each is answered as (talk.go).
	replaced, unlocated map[string]string
	hidden              Hidden // what the user hides on every device (hidden.go)
	// The user's marks on their cameras (cameras.json, cameras.go), and the moves of files they started.
	cameraMarks CameraMarks
	cameraMoves backgroundMoves
	// The user's marks on the folders sound recordings came from (sound-folders.json, soundfolders.go), and the
	// moves of files they started.
	soundMarks SoundFolderMarks
	soundMoves backgroundMoves

	// Held while a file's upload is started, written to or finished, so the same file arriving from
	// two devices (or a retry racing the first try) is written once.
	uploadLocks keyedMutex

	// Taking turns with other processes that have this data folder open (turns.go).
	turns turns
	// Opened only to read (OpenStoreReadOnly): nothing is created or written, and every turn is refused.
	readOnly bool

	// This process has placed a file or rewritten a sidecar since .cache/index.json was last saved, so the next
	// start would read those folders again (RefreshIndexCacheIfChanged).
	indexStale atomic.Bool
	// One refresh of .cache/index.json at a time.
	indexMu sync.Mutex

	// Keep previews (and developed DNGs) in .cache/previews; else each is made, sent and deleted.
	// Set once, before the store serves requests (config.json "preview_cache").
	CachePreviews bool

	// The ffmpeg and ffprobe programs, when installed: an uploaded sound recording's facts are read with ffprobe, and
	// an uploaded WAV is kept as FLAC with ffmpeg. Set once, before the store serves requests.
	FFmpeg, FFprobe string

	// What a new file's camera is read with (ReadCamera), before its turn: libvips in the server, or vipsheader, and
	// ffprobe (FFprobe when it has none). The zero value reads only DNGs. Set once, before the store serves requests.
	CameraTools CameraTools

	// libjxl, when loaded: an uploaded JPEG is kept as JPEG XL (keepjxl.go), a device's JPEG XL of a JPEG is checked,
	// and a JPEG kept so is made again for Verify and GET /media by the JPEG's sha256. Set once, before the store
	// serves requests.
	JXL *JXL

	// Whether two files show the same picture (Previews.Alike), for a Talk preview to give way to its original (talk.go);
	// nil: it can't be told, and both are kept. Set once, before the store serves requests.
	Alike func(ctx context.Context, store *Store, a, b Item) (bool, error)
}

// OpenStore creates the folders it needs and indexes the sidecars already in root.
func OpenStore(root string, now func() time.Time) (*Store, error) { return openStore(root, now, false) }

// OpenStoreReadOnly indexes the sidecars in root without writing anything there: no folders are made,
// .cache/index.json is read but not saved, and every turn (so every write) is refused. For dry runs beside a running
// server (scripts/fix-sources, scripts/read-cameras): the data folder's files and their times stay as they were.
func OpenStoreReadOnly(root string, now func() time.Time) (*Store, error) {
	return openStore(root, now, true)
}

func openStore(root string, now func() time.Time, readOnly bool) (*Store, error) {
	s := &Store{root: root, now: now, items: map[string]*Item{}, encoded: map[string]string{},
		replaced: map[string]string{}, unlocated: map[string]string{}, readOnly: readOnly}
	for _, dir := range []string{filepath.Join(root, "media"), s.uploadsDir()} {
		if readOnly {
			break
		}
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return nil, err
		}
	}
	hidden, err := s.readHidden()
	if err != nil {
		return nil, err
	}
	s.hidden = hidden
	if s.cameraMarks, err = s.readCameraMarks(); err != nil {
		return nil, err
	}
	if s.soundMarks, err = s.readSoundFolderMarks(); err != nil {
		return nil, err
	}
	s.startJournal()
	log.Printf("media: indexing %s", root)
	started := time.Now()
	if err := s.scan(); err != nil {
		return nil, fmt.Errorf("index %s: %w", root, err)
	}
	log.Printf("media: indexed %d files in %s after %s", len(s.items), root, time.Since(started).Round(time.Millisecond))
	if !readOnly {
		// A JPEG being kept as JPEG XL by a process that was stopped halfway (keepjxl.go).
		if err := s.Turn(s.finishReplacements); err != nil {
			log.Printf("media: finishing stopped JPEG XL replacements in %s: %v", root, err)
		}
	}
	return s, nil
}

func (s *Store) Root() string { return s.root }

func (s *Store) uploadsDir() string { return filepath.Join(s.root, ".cache", "uploads") }

// indexItem puts item in the index, with the file it was encoded from (a WAV kept as FLAC, a JPEG kept as JPEG XL),
// which then leaves the index: a JPEG replaced by its JPEG XL in this or another process. A JPEG still on disk after
// its JPEG XL was placed (KeepAsJXL stopped before deleting it) isn't indexed. An old source id is read as the one
// written now (normalizeFacts), so memory holds one id for every file, relabelled or not. Callers hold s.mu.
func (s *Store) indexItem(item *Item) {
	normalizeFacts(&item.Sidecar.Facts)
	sha := item.Sidecar.Sha256
	if to, ok := s.encoded[sha]; ok && to != sha {
		log.Printf("media: %s is kept as JPEG XL (%s) already; left out", item.Path, to)
		return
	}
	if to, ok := s.replaced[sha]; ok && to != sha {
		return // its file waits to be deleted (DeleteReplaced)
	}
	s.items[sha] = item
	for _, r := range item.Sidecar.ReplacedFiles() {
		s.replaced[r.Sha256] = sha
		if r.EncodedFrom != "" {
			s.replaced[r.EncodedFrom] = sha
		}
		delete(s.items, r.Sha256)
	}
	if w := item.Sidecar.Facts.WithoutLocation; w != nil {
		s.unlocated[w.Sha256] = sha
	}
	if e := item.Sidecar.Facts.EncodedFrom; e != nil {
		s.encoded[e.Sha256] = sha
		delete(s.items, e.Sha256)
	}
}

// find is the original with sha256, or the one it is answered as: the FLAC a WAV with that sha256 was kept as, or the
// file that took its place. Callers hold s.mu.
func (s *Store) find(sha256 string) (*Item, bool) {
	for range 8 { // an original that replaced a preview may itself be encoded later, and so on; never a circle
		if item, ok := s.items[sha256]; ok {
			return item, true
		}
		to, ok := s.encoded[sha256]
		if _, there := s.items[to]; !ok || !there && s.replaced[sha256] != "" {
			if to, ok = s.replaced[sha256]; !ok {
				if to, ok = s.unlocated[sha256]; !ok {
					return nil, false
				}
			}
		}
		sha256 = to
	}
	return nil, false
}

// Find is the original with sha256, or, for a WAV kept as FLAC (by an upload or the import), that FLAC: what a device
// holding either one asks about. A Talk preview whose original is here is that original, and a photo without its
// location the whole photo (talk.go). Get answers only an original's own sha256.
func (s *Store) Find(sha256 string) (Item, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	item, ok := s.find(sha256)
	if !ok {
		return Item{}, false
	}
	return *item, true
}

func (s *Store) Get(sha256 string) (Item, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	item, ok := s.items[sha256]
	if !ok {
		return Item{}, false
	}
	return *item, true
}

// Range calls fn with each original the store knows, in no order, after catching up with the other processes.
// fn runs while the index is locked for reading, so it must not call the store.
func (s *Store) Range(fn func(Item)) {
	s.CatchUp()
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, item := range s.items {
		fn(*item)
	}
}

// Missing returns the hashes the store does not have, in the order given, without repeats. A WAV kept as FLAC isn't
// missing. A file that only Talk brought is, so that the device asks to upload it: no bytes are sent, and it becomes the
// device's own (learnFromDevice).
func (s *Store) Missing(hashes []string) []string {
	s.CatchUp()
	s.mu.RLock()
	defer s.mu.RUnlock()
	missing := []string{}
	seen := map[string]bool{}
	for _, h := range hashes {
		if item, ok := s.find(h); (!ok || item.awaitsOwner() && item.isWhole(h)) && !seen[h] {
			missing = append(missing, h)
		}
		seen[h] = true
	}
	return missing
}

// Related lists the edits of sha256 and the files paired with it, oldest upload first.
func (s *Store) Related(sha256 string) (versions, paired []string) {
	s.mu.RLock()
	var versionItems, pairedItems []*Item
	for _, item := range s.items {
		facts := item.Sidecar.Facts
		if facts.VersionOf != nil && *facts.VersionOf == sha256 {
			versionItems = append(versionItems, item)
		}
		if facts.PairedWith != nil && *facts.PairedWith == sha256 {
			pairedItems = append(pairedItems, item)
		}
	}
	s.mu.RUnlock()
	return byUploadTime(versionItems), byUploadTime(pairedItems)
}

func byUploadTime(items []*Item) []string {
	sort.Slice(items, func(i, j int) bool {
		return items[i].Sidecar.Facts.UploadedAt.Before(items[j].Sidecar.Facts.UploadedAt)
	})
	hashes := make([]string, len(items))
	for i, item := range items {
		hashes[i] = item.Sidecar.Sha256
	}
	return hashes
}

// Open opens an original for reading.
func (s *Store) Open(item Item) (*os.File, error) {
	return os.Open(filepath.Join(s.root, filepath.FromSlash(item.Path)))
}

// Usage is what the originals take up: how many photos and videos, and their bytes. Sidecars, uploads in progress
// and previews are left out; they are small, or rebuilt.
type Usage struct {
	Photos, Videos, Audio              int
	PhotoBytes, VideoBytes, AudioBytes int64
}

// Usage counts the originals the view shows (View{} for all of them).
func (s *Store) Usage(v View) Usage {
	s.CatchUp()
	s.mu.RLock()
	defer s.mu.RUnlock()
	var u Usage
	for _, item := range s.items {
		if s.hides(v, *item) {
			continue
		}
		facts := item.Sidecar.Facts
		switch facts.Kind {
		case KindVideo:
			u.Videos++
			u.VideoBytes += facts.Size
		case KindAudio:
			u.Audio++
			u.AudioBytes += facts.Size
		default:
			u.Photos++
			u.PhotoBytes += facts.Size
		}
	}
	return u
}

// RelatedIndex is Related for every original at once: edits and paired files by the sha256 they point at.
func (s *Store) RelatedIndex() (versions, paired map[string][]string) {
	s.mu.RLock()
	var versionItems, pairedItems = map[string][]*Item{}, map[string][]*Item{}
	for _, item := range s.items {
		if v := item.Sidecar.Facts.VersionOf; v != nil {
			versionItems[*v] = append(versionItems[*v], item)
		}
		if p := item.Sidecar.Facts.PairedWith; p != nil {
			pairedItems[*p] = append(pairedItems[*p], item)
		}
	}
	s.mu.RUnlock()
	versions, paired = map[string][]string{}, map[string][]string{}
	for sha, items := range versionItems {
		versions[sha] = byUploadTime(items)
	}
	for sha, items := range pairedItems {
		paired[sha] = byUploadTime(items)
	}
	return versions, paired
}
