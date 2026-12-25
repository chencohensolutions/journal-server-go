// Package media keeps a user's originals in their data folder: each file byte for byte under
// media/YYYY/YYYY-MM/, with a JSON sidecar next to it. The files are the truth; the index in memory
// is rebuilt from the sidecars whenever a store opens. See docs/media.md.
package media

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"time"
)

// SidecarFormat is the version of the sidecar layout written by this server.
const SidecarFormat = 1

type Kind string

const (
	KindPhoto Kind = "photo"
	KindVideo Kind = "video"
	// A sound recording: a recording of an event, a phone call (Facts.Call) or a WhatsApp voice message.
	KindAudio Kind = "audio"
)

type GeoPoint struct {
	Lat float64 `json:"lat"`
	Lon float64 `json:"lon"`
}

// Facts describe the file. The device sends them with the upload (it already read them from
// MediaStore/PhotoKit); the server adds who uploaded it and when.
type Facts struct {
	FileName   string     `json:"fileName"`
	Kind       Kind       `json:"kind"`
	MimeType   string     `json:"mimeType"`
	Size       int64      `json:"size"`
	TakenAt    *time.Time `json:"takenAt"`
	Width      *int       `json:"width"`
	Height     *int       `json:"height"`
	DurationMs *int64     `json:"durationMs"`
	Location   *GeoPoint  `json:"location"`
	Source     *string    `json:"source"`
	// The source as the device, or journal-server import, gave it when the file arrived, kept as it was when the server's
	// rules change Source (SourceOf, Relabel, SetLabels), so nothing it said is lost. Absent when it gave none, and
	// on files placed before Oct 27, 2026 until their source is changed.
	SentFrom *string `json:"sentFrom,omitempty"`
	// Where the file was on the device that uploaded it, as the device names it: Android's folder in shared storage
	// ("Pictures/Telegram/"), an iPhone's album. The device's own evidence of its source, as importedFrom is the
	// import's; absent on imports and on files uploaded before Oct 27, 2026.
	DeviceFolder *string `json:"deviceFolder,omitempty"`
	// The app on screen in a screenshot, as its file name says (Screenshot_20240301_030715_Bumble.jpg → "Bumble").
	// Written as screenshotApp since Oct 27, 2026; sidecars written before have it as app, which is read too.
	ScreenshotApp *string `json:"screenshotApp,omitempty"`
	// The camera that took the photo or video, as its tags say (ReadCamera); absent without tags, and on files placed
	// before Oct 27, 2026 until they are read.
	Camera *Camera `json:"camera,omitempty"`
	// The photo this file is an edit of.
	VersionOf *string `json:"versionOf"`
	// The file this one belongs with: a Live Photo's video names its photo, a RAW its JPEG.
	PairedWith *string   `json:"pairedWith"`
	UploadedAt time.Time `json:"uploadedAt"`
	UploadedBy string    `json:"uploadedBy"`
	// Where journal-server import found the file on the server's disk; absent on uploads from devices.
	ImportedFrom *string `json:"importedFrom,omitempty"`
	// Every folder journal-server import found this file in, from the searched folder down ("phone DCIM/Flowers"):
	// the albums it was kept in, as clues. Copies found later add theirs.
	Folders []string `json:"folders,omitempty"`
	// Who a phone call was with, as the recorder named the file; set only on calls (audio), and the user may correct it (SetCall).
	Call *Call `json:"call,omitempty"`
	// The file this one was encoded from on import (a WAV kept as FLAC), so importing that file again finds this one.
	EncodedFrom *EncodedFrom `json:"encodedFrom,omitempty"`
	// The same file without its location, as Android gives it to other apps, when the phone that uploaded it said: how a
	// photo shared in Talk is known to be this one (talk.go).
	WithoutLocation *WithoutLocation `json:"withoutLocation,omitempty"`
	// When the server last corrected a fact clients show (Relabel, SetLabels, SetCall), so the file comes again in the change feed.
	CorrectedAt *time.Time `json:"correctedAt,omitempty"`
}

// UnmarshalJSON reads facts, taking a screenshot's app from app, its key before Oct 27, 2026, when there is no
// screenshotApp, so older sidecars keep working without being rewritten.
func (f *Facts) UnmarshalJSON(data []byte) error {
	type plain Facts
	var read struct {
		plain
		App *string `json:"app"`
	}
	if err := json.Unmarshal(data, &read); err != nil {
		return err
	}
	*f = Facts(read.plain)
	if f.ScreenshotApp == nil {
		f.ScreenshotApp = read.App
	}
	return nil
}

// Imported reports whether journal-server import placed the file, rather than a device uploading it.
func (f Facts) Imported() bool {
	return f.UploadedBy == "import"
}

// Call is who a recorded phone call was with. Recorders name the file after the contact or, without one, the
// number, so usually only one of the two is known.
type Call struct {
	Contact *string `json:"contact,omitempty"`
	Number  *string `json:"number,omitempty"`
}

// EncodedFrom is the original a file was encoded from, which is not kept: a WAV kept as FLAC, or a JPEG kept as JPEG
// XL (KeepAsJXL), which can be made again from it byte for byte. Devices and imports holding that original find this
// file by its sha256 (Store.Find).
type EncodedFrom struct {
	Sha256   string `json:"sha256"`
	MimeType string `json:"mimeType"`
	Size     int64  `json:"size"`
	// The original's name; written since Oct 28, 2026 (JPEGs kept as JPEG XL), absent on WAVs kept as FLAC before.
	FileName string `json:"fileName,omitempty"`
}

// IsJXLOfJPEG reports whether the file is a JPEG kept as JPEG XL: the JPEG comes back from it byte for byte, and its
// pictures are the JPEG's.
func (f Facts) IsJXLOfJPEG() bool {
	return f.EncodedFrom != nil && f.MimeType == "image/jxl" && IsJPEG(f.EncodedFrom.FileName, f.EncodedFrom.MimeType)
}

// EndedAt is when a video or recording ended: its start plus its length. Nil without both.
func (f Facts) EndedAt() *time.Time {
	if f.TakenAt == nil || f.DurationMs == nil {
		return nil
	}
	end := f.TakenAt.Add(time.Duration(*f.DurationMs) * time.Millisecond)
	return &end
}

// Sidecar is the <file>.json next to an original.
type Sidecar struct {
	Format int    `json:"format"`
	Sha256 string `json:"sha256"`
	Facts  Facts  `json:"facts"`
	// The user's choice to keep the file private (SetPrivate); absent until it is first marked.
	Privacy *Privacy `json:"privacy,omitempty"`
	// The user's choice to tuck the file away (SetTucked); absent until it is first tucked.
	Tucked *Tuck `json:"tucked,omitempty"`
	// What the user wrote about the file and how they arranged it in the apps (SetNote); absent until first written.
	// Kept as is when the facts are rewritten, and carried to the JPEG XL a JPEG is kept as.
	Note *Note `json:"note,omitempty"`
	// Each other app's own note on the file (SetNote with an app other than journal, e.g. "audio-logs"): kept apart
	// from journal's (Note) and from each other, so no app sees or overwrites another's.
	AppNotes map[string]*Note `json:"appNotes,omitempty"`
	// The Talk messages the file was in, when Talk delivered it (talk.go).
	Talk *Talk `json:"talk,omitempty"`
	// What models found in the file (scripts/scan-nudity). Never the user's tags: clients decide what to hide.
	Detected *Detected `json:"detected,omitempty"`
}

// Detected is what models found in a file, one entry per kind of finding.
type Detected struct {
	Nudity *Detection `json:"nudity,omitempty"`
}

// Detection is one model's answer about a file.
type Detection struct {
	// 0 (nothing found) to 1 (sure).
	Score float64 `json:"score"`
	// Which model and version answered ("nudenet-320n"), so a better one can scan again.
	Model     string    `json:"model"`
	ScannedAt time.Time `json:"scannedAt"`
}

// Privacy is whether the user marked a file private. It is kept when they unmark it, so that change has a time
// too and comes in the change feed.
type Privacy struct {
	Private bool      `json:"private"`
	SetAt   time.Time `json:"setAt"`
	// The device that marked it, or the one that uploaded an edit or paired file of a private one.
	SetBy string `json:"setBy,omitempty"`
}

// Tuck is whether the user tucked a file away: a lighter hiding than private. Apps leave a tucked file out of their
// feeds until the user reveals it, and search never finds it; it is still sent, previewed and copied like any other.
// It is kept when the user brings the file back, so that change has a time and comes in the change feed.
type Tuck struct {
	Tucked bool      `json:"tucked"`
	SetAt  time.Time `json:"setAt"`
	// The device that tucked it, or the one that uploaded an edit or paired file of a tucked one.
	SetBy string `json:"setBy,omitempty"`
}

// IsTucked reports whether the user tucked the file away.
func (s Sidecar) IsTucked() bool { return s.Tucked != nil && s.Tucked.Tucked }

// IsPrivate reports whether the user marked the file private.
func (s Sidecar) IsPrivate() bool { return s.Privacy != nil && s.Privacy.Private }

// ChangedAt is the last time the sidecar changed in a way clients see: its upload, a later scan, a correction,
// a private or tucked mark or a note.
func (s Sidecar) ChangedAt() time.Time {
	changed := s.Facts.UploadedAt
	if s.Detected != nil && s.Detected.Nudity != nil && s.Detected.Nudity.ScannedAt.After(changed) {
		changed = s.Detected.Nudity.ScannedAt
	}
	if c := s.Facts.CorrectedAt; c != nil && c.After(changed) {
		changed = *c
	}
	if p := s.Privacy; p != nil && p.SetAt.After(changed) {
		changed = p.SetAt
	}
	if t := s.Tucked; t != nil && t.SetAt.After(changed) {
		changed = t.SetAt
	}
	if t := s.Talk; t != nil && t.SetAt.After(changed) {
		changed = t.SetAt
	}
	if n := s.Note; n != nil && n.SetAt.After(changed) {
		changed = n.SetAt
	}
	for _, n := range s.AppNotes {
		if n != nil && n.SetAt.After(changed) {
			changed = n.SetAt
		}
	}
	return changed
}

// Item is one original known to a store.
type Item struct {
	// Path of the original relative to the data folder, with forward slashes.
	Path    string
	Sidecar Sidecar
}

func (i Item) Sha256() string { return i.Sidecar.Sha256 }

// isWhole reports whether sha names the item itself or what it was encoded from, not a lesser form of it that it is
// answered for (without its location, or a preview it replaced).
func (i Item) isWhole(sha string) bool {
	e := i.Sidecar.Facts.EncodedFrom
	return i.Sidecar.Sha256 == sha || e != nil && e.Sha256 == sha
}

// sidecarPath is where item's sidecar is on disk.
func (s *Store) sidecarPath(item *Item) string {
	return filepath.Join(s.root, filepath.FromSlash(item.Path)) + ".json"
}

// writeSidecar writes a sidecar to path, whole or not at all.
func writeSidecar(path string, sidecar Sidecar) error {
	data, err := json.MarshalIndent(sidecar, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(path, data)
}

// rewriteSidecar replaces an indexed original's sidecar, on disk and in the index, and notes it for the
// other processes. Callers hold s.mu, during a turn.
func (s *Store) rewriteSidecar(item *Item, sidecar Sidecar) error {
	if err := writeSidecar(s.sidecarPath(item), sidecar); err != nil {
		return err
	}
	item.Sidecar = sidecar
	s.indexItem(item)
	s.wrote(item)
	return nil
}

// AddFolders adds folders the file was found in to its sidecar's facts (those it lists already, ignoring
// case, are left out). Only the sidecar is rewritten; the original is never touched.
func (s *Store) AddFolders(sha string, folders []string) (changed bool, err error) {
	err = s.Turn(func() error {
		var err error
		changed, err = s.addFolders(sha, folders)
		return err
	})
	return changed, err
}

func (s *Store) addFolders(sha string, folders []string) (changed bool, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	item, ok := s.items[sha]
	if !ok {
		return false, fmt.Errorf("%s isn't in the data folder", sha)
	}
	sidecar := item.Sidecar
	known := map[string]bool{}
	for _, f := range sidecar.Facts.Folders {
		known[strings.ToLower(f)] = true
	}
	merged := append([]string(nil), sidecar.Facts.Folders...)
	for _, f := range folders {
		if f != "" && !known[strings.ToLower(f)] {
			known[strings.ToLower(f)] = true
			merged = append(merged, f)
		}
	}
	if len(merged) == len(sidecar.Facts.Folders) {
		return false, nil
	}
	sidecar.Facts.Folders = merged
	return true, s.rewriteSidecar(item, sidecar)
}

// SetNudity writes a nudity scan's answer into the file's sidecar, replacing an earlier one. Only the sidecar is
// rewritten; the original is never touched. The file comes again in the change feed (see ChangedAt), so
// ScannedAt is set to now, during the turn: a device's feed position can't have passed it.
func (s *Store) SetNudity(sha string, detection Detection) error {
	return s.Turn(func() error {
		detection.ScannedAt = s.now().UTC()
		return s.setNudity(sha, detection)
	})
}

func (s *Store) setNudity(sha string, detection Detection) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	item, ok := s.items[sha]
	if !ok {
		return fmt.Errorf("%s isn't in the data folder", sha)
	}
	sidecar := item.Sidecar
	detected := Detected{}
	if sidecar.Detected != nil {
		detected = *sidecar.Detected
	}
	detected.Nudity = &detection
	sidecar.Detected = &detected
	return s.rewriteSidecar(item, sidecar)
}

// SetCall replaces who a recorded call was with (Facts.Call), and with it makes a sound recording a call. Like
// Relabel, it sets CorrectedAt, so the file comes again in the change feed. A file that isn't a sound recording is
// refused; one already so is left as it is.
func (s *Store) SetCall(sha string, call Call) (item Item, changed bool, err error) {
	for _, v := range []**string{&call.Contact, &call.Number} {
		if *v != nil {
			if t := strings.TrimSpace(**v); t == "" {
				*v = nil
			} else {
				*v = &t
			}
		}
	}
	err = s.Turn(func() error {
		s.mu.Lock()
		defer s.mu.Unlock()
		found, ok := s.items[sha]
		if !ok {
			return fmt.Errorf("%s isn't in the data folder", sha)
		}
		if found.Sidecar.Facts.Kind != KindAudio {
			return fmt.Errorf("%s is a %s, not a sound recording", sha, found.Sidecar.Facts.Kind)
		}
		if old := found.Sidecar.Facts.Call; old != nil && equalString(old.Contact, call.Contact) && equalString(old.Number, call.Number) {
			item = *found
			return nil
		}
		sidecar := found.Sidecar
		now := s.now().UTC()
		sidecar.Facts.Call = &call
		sidecar.Facts.CorrectedAt = &now
		changed = true
		if err := s.rewriteSidecar(found, sidecar); err != nil {
			return err
		}
		item = *found
		return nil
	})
	return item, changed, err
}

// EncodedFrom finds the file that was encoded on import from the file with this sha256 (a WAV kept as FLAC).
func (s *Store) EncodedFrom(sha string) (Item, bool) {
	s.CatchUp()
	s.mu.RLock()
	defer s.mu.RUnlock()
	if flac, ok := s.encoded[sha]; ok {
		if item, ok := s.items[flac]; ok {
			return *item, true
		}
	}
	return Item{}, false
}

// keepSentFrom keeps the source a file arrived with in SentFrom before it is changed, for files placed before
// SentFrom was written on arrival; one already kept stays as it was.
func keepSentFrom(facts *Facts) {
	if facts.SentFrom == nil {
		facts.SentFrom = facts.Source
	}
}

func equalString(a, b *string) bool { return a == nil && b == nil || a != nil && b != nil && *a == *b }
