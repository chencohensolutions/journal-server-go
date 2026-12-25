package resolver

import (
	"context"
	"strings"

	"github.com/journal/server-go/auth"
	"github.com/journal/server-go/enroll"
	"github.com/journal/server-go/graph/model"
	"github.com/journal/server-go/media"
)

const (
	maxHashesPerQuery = 1000
	maxChangesPerPage = 5000
	maxSearchHits     = 1000
	maxSearchDepth    = 10000 // offset + limit: how far down the matches a page may reach
	maxSearchText     = 1000  // bytes; the model reads 64 tokens at most anyway
)

// store is the data folder of the request's user.
func (r *Resolver) store(ctx context.Context) (*media.Store, error) {
	user := auth.FromContext(ctx)
	if user == nil {
		return nil, coded(CodeUnauthorized, "client certificate required")
	}
	store := r.Library.Store(user.Username)
	if store == nil {
		return nil, coded(CodeNoDataFolder, "no data_folder is configured for %s", user.Username)
	}
	return store, nil
}

// view is what the request's device may see of its user's store (media.View): everything but the user's hidden
// collections, and without private files when the server keeps them from it
// (`journal-server private <serial> withhold`).
type view struct {
	store *media.Store
	media.View
	// The device's app (journal, audio-logs): the note a file shows is this app's own.
	app string
}

func (r *Resolver) view(ctx context.Context) (view, error) {
	store, err := r.store(ctx)
	if err != nil {
		return view{}, err
	}
	return view{store, auth.ViewFor(ctx, store), auth.AppFromContext(ctx)}, nil
}

// hides reports whether the device may not see item.
func (v view) hides(item media.Item) bool { return v.store.Hides(v.View, item) }

// hidesSha is hides for the file sha (a JPEG kept as JPEG XL by either sha256: Store.Find).
func (v view) hidesSha(sha string) bool {
	item, ok := v.store.Find(sha)
	return ok && v.hides(item)
}

// hidesFrom is whether the device asking (ctx) may not see the file sha. The field resolvers of Media ask it, so a
// Media that reached a device some other way never brings what an index holds about a file kept from it.
func (r *Resolver) hidesFrom(ctx context.Context, sha string) bool {
	v, err := r.view(ctx)
	return err != nil || v.hidesSha(sha)
}

// visible leaves out of hashes the files the device may not see.
func (v view) visible(hashes []string) []string {
	if !v.WithholdPrivate && v.Hidden.IsEmpty() {
		return hashes
	}
	var shown []string
	for _, sha := range hashes {
		if !v.hidesSha(sha) {
			shown = append(shown, sha)
		}
	}
	return shown
}

// changePage is a page of the feed as the device may see it: files it may not see come as deleted, and as hidden
// when the user hides them (the device leaves out its own copy too). A JPEG kept as JPEG XL comes as deleted right
// before its JPEG XL: the server has it under the JPEG XL's sha256 from then on (its encodedFrom names the JPEG). When
// the user hides it, the JPEG comes as hidden too, so a device leaves out its own copy of the JPEG as well.
func (v view) changePage(items []media.Item, next string, remaining int) *model.ChangePage {
	versions, paired := v.store.RelatedIndex()
	changes := make([]*model.Change, 0, len(items))
	for _, item := range items {
		hidden := v.hides(item) && v.store.Hides(media.View{Hidden: v.Hidden}, item)
		if item.Sidecar.Facts.IsJXLOfJPEG() {
			changes = append(changes, &model.Change{Kind: model.ChangeKindMedia, Deleted: true, Hidden: hidden,
				Path: "media/" + item.Sidecar.Facts.EncodedFrom.Sha256})
		}
		// What gave way to this file (a Talk preview to its original) is gone from now on too.
		for _, r := range item.Sidecar.ReplacedFiles() {
			for _, sha := range []string{r.Sha256, r.EncodedFrom} {
				if sha != "" {
					changes = append(changes, &model.Change{Kind: model.ChangeKindMedia, Deleted: true, Hidden: hidden, Path: "media/" + sha})
				}
			}
		}
		change := &model.Change{Kind: model.ChangeKindMedia, Path: "media/" + item.Sha256()}
		if v.hides(item) {
			change.Deleted = true
			change.Hidden = hidden
		} else {
			change.Media = v.toMediaWith(item, versions[item.Sha256()], paired[item.Sha256()])
		}
		changes = append(changes, change)
	}
	return &model.ChangePage{Changes: changes, Cursor: next, HasMore: remaining > 0, Remaining: remaining}
}

func (v view) toMedia(item media.Item) *model.Media {
	versions, paired := v.store.Related(item.Sha256())
	return v.toMediaWith(item, versions, paired)
}

// toMediaWith is item as the device may see it: edits and paired files it may not see are left out.
func (v view) toMediaWith(item media.Item, versions, paired []string) *model.Media {
	m := toMediaWith(item, v.visible(versions), v.visible(paired), v.app)
	if m.VersionOf != nil && v.hidesSha(*m.VersionOf) {
		m.VersionOf = nil
	}
	if m.PairedWith != nil && v.hidesSha(*m.PairedWith) {
		m.PairedWith = nil
	}
	return m
}

func toMediaWith(item media.Item, versions, paired []string, app string) *model.Media {
	facts := item.Sidecar.Facts
	if versions == nil {
		versions = []string{}
	}
	if paired == nil {
		paired = []string{}
	}
	m := &model.Media{
		Sha256:        item.Sha256(),
		Kind:          model.MediaKindPhoto,
		FileName:      facts.FileName,
		MimeType:      facts.MimeType,
		Size:          facts.Size,
		TakenAt:       facts.TakenAt,
		EndedAt:       facts.EndedAt(),
		Width:         facts.Width,
		Height:        facts.Height,
		DurationMs:    facts.DurationMs,
		Source:        facts.Source,
		ScreenshotApp: facts.ScreenshotApp,
		App:           facts.ScreenshotApp,
		VersionOf:     facts.VersionOf,
		Versions:      versions,
		PairedWith:    facts.PairedWith,
		Paired:        paired,
		UploadedAt:    facts.UploadedAt,
		UploadedBy:    facts.UploadedBy,
		Private:       item.Sidecar.IsPrivate(),
		Tucked:        item.Sidecar.IsTucked(),
		URL:           "/media/" + item.Sha256(),
	}
	switch facts.Kind {
	case media.KindVideo:
		m.Kind = model.MediaKindVideo
	case media.KindAudio:
		m.Kind = model.MediaKindAudio
	}
	if c := facts.Camera; c != nil {
		m.Camera = &model.Camera{Make: c.Make, Model: c.Model}
	}
	if c := facts.Call; c != nil {
		m.Call = &model.Call{Contact: c.Contact, Number: c.Number}
	}
	if e := facts.EncodedFrom; e != nil {
		m.EncodedFrom = &model.EncodedFrom{Sha256: e.Sha256, MimeType: e.MimeType, Size: e.Size, FileName: blankToNil(&e.FileName)}
	}
	if facts.Location != nil {
		m.Location = &model.GeoPoint{Lat: facts.Location.Lat, Lon: facts.Location.Lon}
	}
	if d := item.Sidecar.Detected; d != nil && d.Nudity != nil {
		score := d.Nudity.Score
		m.Nudity = &score
	}
	if note := item.Sidecar.NoteContentOf(app); note != nil {
		text, version := string(note), item.Sidecar.NoteVersionOf(app)
		m.Note, m.NoteVersion = &text, &version
	}
	return m
}

// blankToNil is nil for a missing or blank name.
func blankToNil(s *string) *string {
	if s == nil || strings.TrimSpace(*s) == "" {
		return nil
	}
	t := strings.TrimSpace(*s)
	return &t
}

// soundDevice is the enrolled device making the request when it is an app made for sound recordings (Audio Logs).
func (r *Resolver) soundDevice(ctx context.Context) (enroll.Device, bool) {
	if r.Enrollment == nil || r.Enrollment.Registry == nil {
		return enroll.Device{}, false
	}
	device, ok := r.Enrollment.Registry.Find(auth.SerialFromContext(ctx))
	if !ok || !device.SeesSoundRecordings() {
		return enroll.Device{}, false
	}
	return device, true
}

// deref is *s, or "" for nil.
func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// appDataOf is an app's data as the schema has it.
func appDataOf(name string, data media.AppData) *model.AppData {
	out := &model.AppData{Name: name}
	if len(data.Content) > 0 {
		content, version := string(data.Content), data.Version
		out.Content, out.Version = &content, &version
	}
	return out
}
