package media

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode"
)

// What the Talk server delivers (docs/talk.md): every picture, video and voice message of the user's Talk account,
// kept here for good. A delivered file is an original like any other, with SourceTalk and, in its sidecar's talk, the
// messages it was in. One file is kept of each thing, whichever side brings it first:
//
//   - A file already here gets the message added to its sidecar.
//   - Talk sends previews of pictures and videos, and names the original each was made from. The original, whether Talk
//     or a phone's backup brings it, takes the preview's place (absorb), and a preview that comes after its original
//     isn't kept. The preview's own file is deleted only once every copy has the original (DeleteReplaced).
//   - Android takes the location out of a file before it gives it to Talk, so its bytes aren't those the backup sends.
//     The phone tells the sha256 of both (Facts.WithoutLocation), and the whole file takes the other's place.
//
// A name in a message (the original's sha256) is only a claim of whoever sent it, so a preview gives way only when the
// two also look alike (Store.Alike). Whenever that can't be told, both files are kept.

// SourceTalk is the kind of a file Talk delivered.
const SourceTalk = folderPrefix + "talk"

// UploadedByTalk is Facts.UploadedBy of a file Talk delivered.
const UploadedByTalk = "talk-server"

// FromTalk reports whether Talk delivered the file, rather than a device or an import.
func (f Facts) FromTalk() bool { return f.UploadedBy == UploadedByTalk }

// TalkMessage is one Talk message a file was in.
type TalkMessage struct {
	// The message's id in Talk, and the file's place among the message's files.
	ID   string `json:"id"`
	Item int    `json:"item,omitempty"`
	// The chat: its id in Talk, and its name as the user had it.
	Chat     string `json:"chat"`
	ChatName string `json:"chatName,omitempty"`
	// Who sent it: their id in Talk and their name as the user had it; Mine when the user did.
	From     string    `json:"from"`
	FromName string    `json:"fromName,omitempty"`
	Mine     bool      `json:"mine,omitempty"`
	SentAt   time.Time `json:"sentAt"`
	Caption  string    `json:"caption,omitempty"`
}

func (m TalkMessage) same(other TalkMessage) bool {
	return m.ID == other.ID && m.Item == other.Item && m.Chat == other.Chat
}

// TalkOriginal is the file a Talk preview was made from, as its message names it.
type TalkOriginal struct {
	Sha256   string `json:"sha256"`
	Size     int64  `json:"size,omitempty"`
	FileName string `json:"fileName,omitempty"`
}

// ReplacedFile is a file whose place this one took: it is only ever answered as this one.
type ReplacedFile struct {
	Sha256 string `json:"sha256"`
	Size   int64  `json:"size,omitempty"`
	// The file it was encoded from, when it was itself encoded (a JPEG kept as JPEG XL).
	EncodedFrom string `json:"encodedFrom,omitempty"`
	// Where it was in the data folder; absent for one that was never placed.
	Path string `json:"path,omitempty"`
}

// Talk is what the sidecar says of a file's Talk messages.
type Talk struct {
	Messages []TalkMessage `json:"messages"`
	// The sha256 of each file Talk brought whole that is now this one: what Talk may read back.
	Delivered []string `json:"delivered,omitempty"`
	// Set on a preview.
	PreviewOf *TalkOriginal  `json:"previewOf,omitempty"`
	Replaced  []ReplacedFile `json:"replaced,omitempty"`
	SetAt     time.Time      `json:"setAt"`
}

// clone is a copy of t that shares no list with it, to change; an empty one for nil.
func (t *Talk) clone() *Talk {
	if t == nil {
		return &Talk{}
	}
	c := *t
	c.Messages, c.Delivered, c.Replaced = slices.Clone(t.Messages), slices.Clone(t.Delivered), slices.Clone(t.Replaced)
	return &c
}

func (t *Talk) hasMessage(m TalkMessage) bool {
	return t != nil && slices.ContainsFunc(t.Messages, m.same)
}

func (t *Talk) addMessage(m TalkMessage) {
	if !t.hasMessage(m) {
		t.Messages = append(t.Messages, m)
	}
}

func (t *Talk) addDelivered(sha string) {
	if !slices.Contains(t.Delivered, sha) {
		t.Delivered = append(t.Delivered, sha)
	}
}

func (t *Talk) addReplaced(r ReplacedFile) {
	if !slices.ContainsFunc(t.Replaced, func(o ReplacedFile) bool { return o.Sha256 == r.Sha256 }) {
		t.Replaced = append(t.Replaced, r)
	}
}

// ReplacedFiles are the files whose place this one took.
func (s Sidecar) ReplacedFiles() []ReplacedFile {
	if s.Talk == nil {
		return nil
	}
	return s.Talk.Replaced
}

// WithoutLocation is the same photo or video with only its location taken out, as Android gives it to other apps.
type WithoutLocation struct {
	Sha256 string `json:"sha256"`
	Size   int64  `json:"size"`
}

// TalkFile is a file Talk delivers, with the message it was in.
type TalkFile struct {
	Sha256     string        `json:"sha256"`
	Size       int64         `json:"size"`
	FileName   string        `json:"fileName"`
	MimeType   string        `json:"mimeType"`
	Kind       Kind          `json:"kind"`
	TakenAt    *time.Time    `json:"takenAt,omitempty"`
	Width      *int          `json:"width,omitempty"`
	Height     *int          `json:"height,omitempty"`
	DurationMs *int64        `json:"durationMs,omitempty"`
	PreviewOf  *TalkOriginal `json:"previewOf,omitempty"`
	Message    TalkMessage   `json:"message"`
}

// The longest texts a Talk file may come with.
const (
	maxTalkName    = 300
	maxTalkCaption = 64 << 10
)

func (f TalkFile) request() UploadRequest {
	source := SourceTalk
	taken := f.TakenAt
	if taken == nil {
		taken = &f.Message.SentAt
	}
	return UploadRequest{Sha256: f.Sha256, Size: f.Size, FileName: f.FileName, MimeType: f.MimeType, Kind: f.Kind,
		TakenAt: taken, Width: f.Width, Height: f.Height, DurationMs: f.DurationMs, Source: &source,
		UploadedBy: UploadedByTalk,
		Talk:       &Talk{Messages: []TalkMessage{f.Message}, Delivered: []string{f.Sha256}, PreviewOf: f.PreviewOf}}
}

func (f TalkFile) validate() error {
	if err := f.request().validate(); err != nil {
		return err
	}
	m := f.Message
	if m.ID == "" || m.Chat == "" || m.From == "" || m.SentAt.IsZero() || m.Item < 0 {
		return &InvalidRequestError{"message needs its id, chat, from and sentAt"}
	}
	for _, s := range []string{f.FileName, m.ID, m.Chat, m.ChatName, m.From, m.FromName} {
		if len(s) > maxTalkName || strings.ContainsFunc(s, unicode.IsControl) {
			return &InvalidRequestError{fmt.Sprintf("names must be at most %d bytes, without control characters", maxTalkName)}
		}
	}
	if len(m.Caption) > maxTalkCaption {
		return &InvalidRequestError{"the caption is too long"}
	}
	if o := f.PreviewOf; o != nil && (!IsSha256(o.Sha256) || o.Sha256 == f.Sha256 || o.Size < 0 || len(o.FileName) > maxTalkName) {
		return &InvalidRequestError{"previewOf must name another file"}
	}
	return nil
}

// TalkResult holds exactly one of Item (the file is kept, with its message), Rejected or Upload.
type TalkResult struct {
	Item     *Item
	Rejected Rejection
	Upload   *Upload
}

type talkSession struct {
	File      TalkFile  `json:"file"`
	ExpiresAt time.Time `json:"expiresAt"`
}

func (s *Store) talkDir() string { return filepath.Join(s.root, ".cache", "talk") }

// talkPartialRel is a file on its way from Talk, relative to the data folder. It is kept apart from the devices'
// uploads, so neither side continues, or finds, what the other began.
func talkPartialRel(sha string) string { return ".cache/talk/" + sha + ".partial" }

func (s *Store) talkPartial(sha string) string {
	return filepath.Join(s.root, filepath.FromSlash(talkPartialRel(sha)))
}
func (s *Store) talkSessionPath(sha string) string { return filepath.Join(s.talkDir(), sha+".json") }

// StartTalk begins the delivery of a file from Talk, or continues one. A file Talk brought before only gets the message.
// One that is here from elsewhere is asked for all the same: having the bytes is what shows that Talk may read it back,
// so naming a sha256 alone gets nothing, nor tells whether the file is here.
func (s *Store) StartTalk(file TalkFile) (TalkResult, error) {
	if err := file.validate(); err != nil {
		return TalkResult{}, err
	}
	unlock := s.uploadLocks.Lock("talk/" + file.Sha256)
	defer unlock()
	s.CatchUp()
	if _, ok := s.TalkItem(file.Sha256); ok {
		item, err := s.addTalk(file, nil)
		return TalkResult{Item: item}, err
	}
	if file.Size > MaxFileSize {
		return TalkResult{Rejected: RejectTooLarge}, nil
	}
	if err := os.MkdirAll(s.talkDir(), 0o755); err != nil {
		return TalkResult{}, err
	}
	partial := s.talkPartial(file.Sha256)
	var offset int64
	if previous, err := s.loadTalkSession(file.Sha256); err == nil && previous.File.Size == file.Size {
		if info, err := os.Stat(partial); err == nil {
			offset = info.Size()
		}
	} else if err := os.Remove(partial); err != nil && !os.IsNotExist(err) {
		return TalkResult{}, err
	}
	if offset >= file.Size { // whole, but not filed: tried again, else from the start (StartUpload)
		item, err := s.finishTalk(file)
		if err == nil {
			return TalkResult{Item: item}, nil
		}
		log.Printf("media: %s from Talk held in full but not filed, starting over: %v", file.Sha256, err)
		if err := os.Remove(partial); err != nil && !os.IsNotExist(err) {
			return TalkResult{}, err
		}
		offset = 0
	}
	if free, err := freeBytes(s.root); err == nil && free < uint64(file.Size-offset)+spaceReserve {
		return TalkResult{Rejected: RejectNoSpace}, nil
	}
	f, err := os.OpenFile(partial, os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return TalkResult{}, err
	}
	if err := f.Close(); err != nil {
		return TalkResult{}, err
	}
	session := talkSession{File: file, ExpiresAt: s.now().Add(UploadLifetime).UTC()}
	data, err := json.Marshal(session)
	if err != nil {
		return TalkResult{}, err
	}
	if err := writeFileAtomic(s.talkSessionPath(file.Sha256), data); err != nil {
		return TalkResult{}, err
	}
	return TalkResult{Upload: &Upload{Offset: offset, ExpiresAt: session.ExpiresAt}}, nil
}

func (s *Store) loadTalkSession(sha string) (talkSession, error) {
	var session talkSession
	data, err := os.ReadFile(s.talkSessionPath(sha))
	if err != nil {
		return session, err
	}
	err = json.Unmarshal(data, &session)
	return session, err
}

// WriteTalkChunk appends a piece of a file StartTalk began, as WriteChunk does for a device's.
func (s *Store) WriteTalkChunk(sha string, start, total int64, body io.Reader, length int64) (ChunkResult, error) {
	unlock := s.uploadLocks.Lock("talk/" + sha)
	defer unlock()
	if item, ok := s.TalkItem(sha); ok {
		return ChunkResult{Offset: total, Item: &item}, nil
	}
	session, err := s.loadTalkSession(sha)
	if err != nil {
		return ChunkResult{}, ErrNoUpload
	}
	if total != session.File.Size {
		return ChunkResult{}, ErrSizeMismatch
	}
	offset, err := appendChunk(s.talkPartial(sha), start, total, body, length)
	if err != nil || offset < total {
		return ChunkResult{Offset: offset}, err
	}
	item, err := s.finishTalk(session.File)
	if err != nil {
		return ChunkResult{}, err
	}
	return ChunkResult{Offset: total, Item: item}, nil
}

// TalkItem is the file that holds what Talk delivered as sha: that file, or the original that took its place. Nothing
// for a file Talk didn't bring, though it may be here.
func (s *Store) TalkItem(sha string) (Item, bool) {
	item, ok := s.Find(sha)
	if !ok || item.Sidecar.Talk == nil || !slices.Contains(item.Sidecar.Talk.Delivered, sha) {
		return Item{}, false
	}
	return item, true
}

// finishTalk files a file whose bytes are all here: on the one that is here already, or in its month folder.
func (s *Store) finishTalk(file TalkFile) (*Item, error) {
	partial := s.talkPartial(file.Sha256)
	done := func() {
		os.Remove(partial)
		os.Remove(s.talkSessionPath(file.Sha256))
	}
	sum, err := HashFile(partial)
	if err != nil {
		return nil, err
	}
	if sum != file.Sha256 {
		done()
		return nil, ErrHashMismatch
	}
	req := file.request()
	arrived := Item{Path: talkPartialRel(file.Sha256), Sidecar: Sidecar{Sha256: file.Sha256, Facts: Facts{
		FileName: req.FileName, Kind: req.Kind, MimeType: req.MimeType, Size: req.Size, DurationMs: req.DurationMs}}}
	if _, ok := s.Find(file.Sha256); ok {
		item, err := s.addTalk(file, nil)
		if err == nil {
			done()
		}
		return item, err
	}
	if better, ok := s.betterThan(arrived, file); ok {
		item, err := s.addTalk(file, &better)
		if err == nil {
			done()
		}
		return item, err
	}
	taken := req.TakenAt
	from, req, cleanup, err := s.prepare(partial, req)
	defer cleanup()
	if err != nil {
		return nil, err
	}
	req.TakenAt = taken // Talk knows when; a voice message's own file says when it was packed
	if req.Location == nil {
		req.Location = ReadLocation(context.Background(), s.CameraTools.WithFFprobe(s.FFprobe), from, req.Kind)
	}
	req.replaces = s.replacedBy(from, req)
	var item *Item
	err = s.Turn(func() error {
		if _, ok := s.Find(file.Sha256); ok {
			item, err = s.addTalkInTurn(file, nil)
			return err
		}
		item, err = s.place(from, req)
		return err
	})
	if err != nil {
		return nil, err
	}
	done()
	return item, nil
}

// addTalk adds a delivered file's message to the file here that has the same bytes, or, with better, to the original
// that is kept instead of it.
func (s *Store) addTalk(file TalkFile, better *Item) (item *Item, err error) {
	err = s.Turn(func() error {
		item, err = s.addTalkInTurn(file, better)
		return err
	})
	return item, err
}

func (s *Store) addTalkInTurn(file TalkFile, better *Item) (*Item, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	sha := file.Sha256
	if better != nil {
		sha = better.Sha256()
	}
	found, ok := s.find(sha)
	if !ok {
		return nil, fmt.Errorf("%s isn't in the data folder", sha)
	}
	talk := found.Sidecar.Talk.clone()
	if talk.hasMessage(file.Message) && slices.Contains(talk.Delivered, file.Sha256) {
		copied := *found
		return &copied, nil
	}
	talk.addMessage(file.Message)
	talk.addDelivered(file.Sha256)
	if better != nil {
		talk.addReplaced(ReplacedFile{Sha256: file.Sha256, Size: file.Size})
	}
	talk.SetAt = s.now().UTC()
	sidecar := found.Sidecar
	sidecar.Talk = talk
	if err := s.rewriteSidecar(found, sidecar); err != nil {
		return nil, err
	}
	copied := *found
	return &copied, nil
}

// originalName and originalSize are what the file was before it was encoded here (a JPEG kept as JPEG XL).
func originalName(f Facts) string {
	if f.EncodedFrom != nil && f.EncodedFrom.FileName != "" {
		return f.EncodedFrom.FileName
	}
	return f.FileName
}

func originalSize(f Facts) int64 {
	if f.EncodedFrom != nil {
		return f.EncodedFrom.Size
	}
	return f.Size
}

// locationSlack is how far the sizes of a file with its location and without may differ.
const locationSlack = 64 << 10

// maybeSame reports whether two files may be one, told apart only by a location: the same name and about the same size.
// It only finds what is worth comparing.
func maybeSame(nameA string, sizeA int64, nameB string, sizeB int64) bool {
	diff := sizeA - sizeB
	return nameA != "" && strings.EqualFold(nameA, nameB) && sizeA > 0 && sizeB > 0 && diff <= locationSlack && -diff <= locationSlack
}

// betterThan is the file here that a file just arrived from Talk is only another form of: the original a preview was
// made from, or the same photo with its location.
func (s *Store) betterThan(arrived Item, file TalkFile) (Item, bool) {
	if file.Kind == KindAudio {
		return Item{}, false
	}
	name, size := file.FileName, file.Size
	var named *Item
	if o := file.PreviewOf; o != nil {
		name, size = o.FileName, o.Size
		if item, ok := s.Find(o.Sha256); ok {
			named = &item
		}
	}
	var candidates []Item
	if named != nil {
		candidates = append(candidates, *named)
	} else {
		s.mu.RLock()
		for _, item := range s.items {
			if maybeSame(name, size, originalName(item.Sidecar.Facts), originalSize(item.Sidecar.Facts)) {
				candidates = append(candidates, *item)
			}
		}
		s.mu.RUnlock()
	}
	for _, c := range candidates {
		if t := c.Sidecar.Talk; c.Sidecar.Facts.Kind != file.Kind || t != nil && t.PreviewOf != nil {
			continue
		}
		if s.alike(arrived, c) {
			return c, true
		}
	}
	return Item{}, false
}

// replacedBy are the files from Talk that the one about to be placed takes the place of (their sha256s): the previews
// made from it, and the same photo without its location. from is the file, checked and encoded, in the data folder.
func (s *Store) replacedBy(from string, req UploadRequest) []string {
	if req.Kind == KindAudio || req.Talk != nil && req.Talk.PreviewOf != nil {
		return nil
	}
	rel, err := filepath.Rel(s.root, from)
	if err != nil {
		return nil
	}
	arrived := Item{Path: filepath.ToSlash(rel), Sidecar: Sidecar{Sha256: req.Sha256, Facts: Facts{FileName: req.FileName,
		Kind: req.Kind, MimeType: req.MimeType, Size: req.Size, DurationMs: req.DurationMs, EncodedFrom: req.EncodedFrom}}}
	return s.replacedByItem(arrived, req.WithoutLocation)
}

func (s *Store) replacedByItem(arrived Item, without *WithoutLocation) []string {
	facts := arrived.Sidecar.Facts
	names := map[string]bool{arrived.Sha256(): true}
	if facts.EncodedFrom != nil {
		names[facts.EncodedFrom.Sha256] = true
	}
	if without != nil {
		names[without.Sha256] = true
	}
	name, size := originalName(facts), originalSize(facts)
	var sure []string
	var maybe []Item
	s.mu.RLock()
	for _, item := range s.items {
		f, talk := item.Sidecar.Facts, item.Sidecar.Talk
		if talk == nil || !f.FromTalk() || f.Kind != facts.Kind || item.Sidecar.Sha256 == arrived.Sha256() {
			continue
		}
		switch o := talk.PreviewOf; {
		case o == nil && without != nil && (item.Sidecar.Sha256 == without.Sha256 ||
			f.EncodedFrom != nil && f.EncodedFrom.Sha256 == without.Sha256):
			// The user's own phone says these are one photo.
			sure = append(sure, item.Sidecar.Sha256)
		case o == nil && maybeSame(name, size, originalName(f), originalSize(f)),
			o != nil && (names[o.Sha256] || maybeSame(name, size, o.FileName, o.Size)):
			maybe = append(maybe, *item)
		}
	}
	s.mu.RUnlock()
	for _, item := range maybe {
		if s.alike(item, arrived) {
			sure = append(sure, item.Sha256())
		}
	}
	return sure
}

// alike asks Alike whether two files show the same picture; false when it can't be told.
func (s *Store) alike(a, b Item) bool {
	if s.Alike == nil {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	same, err := s.Alike(ctx, s, a, b)
	if err != nil {
		log.Printf("media: comparing %s and %s: %v; both are kept", a.Path, b.Path, err)
		return false
	}
	return same
}

// absorb has sidecar take the place of the files replaced (Talk's): their messages, and what the user chose and wrote
// about them where sidecar says nothing. Callers hold s.mu, in a turn, and write sidecar after.
func (s *Store) absorb(sidecar *Sidecar, replaced []string) {
	var talk *Talk
	for _, sha := range replaced {
		old, ok := s.items[sha]
		if !ok || old.Sidecar.Talk == nil {
			continue
		}
		if talk == nil {
			talk = sidecar.Talk.clone()
		}
		for _, m := range old.Sidecar.Talk.Messages {
			talk.addMessage(m)
		}
		for _, d := range old.Sidecar.Talk.Delivered {
			talk.addDelivered(d)
		}
		for _, r := range old.Sidecar.Talk.Replaced {
			talk.addReplaced(r)
		}
		r := ReplacedFile{Sha256: sha, Size: old.Sidecar.Facts.Size, Path: old.Path}
		if e := old.Sidecar.Facts.EncodedFrom; e != nil {
			r.EncodedFrom = e.Sha256
		}
		talk.addReplaced(r)
		if sidecar.Facts.Location == nil { // a preview may say where, and an original Android took the place out of not
			sidecar.Facts.Location = old.Sidecar.Facts.Location
		}
		if sidecar.Privacy == nil {
			sidecar.Privacy = old.Sidecar.Privacy
		}
		if sidecar.Tucked == nil {
			sidecar.Tucked = old.Sidecar.Tucked
		}
		if sidecar.Note == nil {
			sidecar.Note = old.Sidecar.Note
		}
		if sidecar.AppNotes == nil {
			sidecar.AppNotes = old.Sidecar.AppNotes
		}
	}
	if talk != nil {
		talk.SetAt = s.now().UTC()
		sidecar.Talk = talk
	}
}

// awaitsOwner reports whether the file is here only because Talk brought it whole: a device that has it too makes it the
// user's own.
func (i Item) awaitsOwner() bool {
	return i.Sidecar.Facts.FromTalk() && i.Sidecar.Talk != nil && i.Sidecar.Talk.PreviewOf == nil
}

// learnFromDevice records on a file here what a device that has it too says of it. One Talk brought becomes the
// device's upload: the user's own photo, with its date, place and folder, out of the Talk collection. One whose phone
// says what it is without its location takes the place of what Talk brought of it.
func (s *Store) learnFromDevice(item Item, req UploadRequest) (*Item, error) {
	var replaced []string
	if req.WithoutLocation != nil {
		replaced = s.replacedByItem(item, req.WithoutLocation)
	}
	var updated *Item
	err := s.Turn(func() error {
		s.mu.Lock()
		defer s.mu.Unlock()
		found, ok := s.items[item.Sha256()]
		if !ok {
			return fmt.Errorf("%s isn't in the data folder", item.Sha256())
		}
		now := s.now().UTC()
		sidecar := found.Sidecar
		facts := &sidecar.Facts
		if req.WithoutLocation != nil {
			facts.WithoutLocation = req.WithoutLocation
		}
		if found.awaitsOwner() {
			facts.UploadedBy, facts.SentFrom, facts.DeviceFolder = req.UploadedBy, req.Source, req.Folder
			facts.VersionOf, facts.PairedWith = req.VersionOf, req.PairedWith
			if req.TakenAt != nil {
				facts.TakenAt = req.TakenAt
			}
			if req.Location != nil {
				facts.Location = req.Location
			}
			facts.Source = nil
			source, app := SourceOf(*facts, s.cameraMarks, s.marksOnlyLocked())
			facts.Source, facts.ScreenshotApp = &source, app
			facts.CorrectedAt = &now
		}
		s.absorb(&sidecar, replaced)
		if err := s.rewriteSidecar(found, sidecar); err != nil {
			return err
		}
		for _, sha := range replaced {
			s.relink(sha, found, now)
		}
		copied := *found
		updated = &copied
		return nil
	})
	return updated, err
}

// DeleteReplaced deletes the files whose place another took, each once the other is whole on this disk and safe says
// that it is everywhere else it should be (in every copy). Until then the old file waits beside it, in no list.
func (s *Store) DeleteReplaced(ctx context.Context, safe func(Item) bool) {
	s.CatchUp()
	var items []Item
	s.mu.RLock()
	for _, item := range s.items {
		if len(item.Sidecar.ReplacedFiles()) > 0 {
			items = append(items, *item)
		}
	}
	s.mu.RUnlock()
	for _, item := range items {
		checked := false
		for _, r := range item.Sidecar.ReplacedFiles() {
			if ctx.Err() != nil {
				return
			}
			if r.Path == "" || !s.isReplacedFile(r) {
				continue
			}
			if !checked {
				if verdict, err := s.Verify(ctx, item.Sha256()); err != nil || verdict != VerifyOK || !safe(item) {
					break
				}
				checked = true
			}
			if err := s.deleteReplaced(item, r); err != nil {
				log.Printf("media: %s gave way to %s, but it could not be deleted: %v", r.Path, item.Path, err)
			}
		}
	}
}

// isReplacedFile reports whether r is still on disk, told by its sidecar.
func (s *Store) isReplacedFile(r ReplacedFile) bool {
	data, err := os.ReadFile(filepath.Join(s.root, filepath.FromSlash(r.Path)) + ".json")
	if err != nil {
		return false
	}
	var sidecar Sidecar
	return json.Unmarshal(data, &sidecar) == nil && sidecar.Sha256 == r.Sha256 && sidecar.Facts.FromTalk()
}

func (s *Store) deleteReplaced(by Item, r ReplacedFile) error {
	return s.Turn(func() error {
		s.mu.Lock()
		defer s.mu.Unlock()
		if _, ok := s.items[by.Sha256()]; !ok || !s.isReplacedFile(r) {
			return nil
		}
		file := filepath.Join(s.root, filepath.FromSlash(r.Path))
		// Its sidecar first, so what a stop leaves is a file no sidecar names.
		if err := os.Remove(file + ".json"); err != nil {
			return err
		}
		if err := os.Remove(file); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		s.indexStale.Store(true)
		log.Printf("media: %s is deleted: %s took its place", r.Path, by.Path)
		return nil
	})
}

// purgeTalk deletes deliveries from Talk that weren't continued in time.
func (s *Store) purgeTalk() error {
	entries, err := os.ReadDir(s.talkDir())
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, entry := range entries {
		sha, _, _ := strings.Cut(entry.Name(), ".")
		if !IsSha256(sha) {
			continue
		}
		func() {
			unlock := s.uploadLocks.Lock("talk/" + sha)
			defer unlock()
			if session, err := s.loadTalkSession(sha); err == nil && s.now().Before(session.ExpiresAt) {
				return
			}
			os.Remove(s.talkPartial(sha))
			os.Remove(s.talkSessionPath(sha))
		}()
	}
	return nil
}

// TalkUsage is how many files here were in Talk messages, and when the last was added.
func (s *Store) TalkUsage() (files int, last time.Time) {
	s.Range(func(item Item) {
		if t := item.Sidecar.Talk; t != nil {
			files++
			if t.SetAt.After(last) {
				last = t.SetAt
			}
		}
	})
	return files, last
}
