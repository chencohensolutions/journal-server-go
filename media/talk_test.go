package media

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func talkStore(t *testing.T, alike bool) (*Store, string) {
	t.Helper()
	root := t.TempDir()
	return openTalkStore(t, root, alike), root
}

func openTalkStore(t *testing.T, root string, alike bool) *Store {
	t.Helper()
	s, err := OpenStore(root, time.Now)
	if err != nil {
		t.Fatal(err)
	}
	s.Alike = func(_ context.Context, s *Store, a, b Item) (bool, error) {
		for _, item := range []Item{a, b} { // both must be there to compare
			if _, err := os.Stat(filepath.Join(s.root, filepath.FromSlash(item.Path))); err != nil {
				return false, err
			}
		}
		return alike, nil
	}
	return s
}

func talkFile(data []byte, name, message string) TalkFile {
	kind, mime := KindPhoto, "image/webp"
	if strings.HasSuffix(name, ".mp4") {
		kind, mime = KindVideo, "video/mp4"
	}
	if strings.HasSuffix(name, ".opus") {
		kind, mime = KindAudio, "audio/ogg"
	}
	return TalkFile{Sha256: shaOf(data), Size: int64(len(data)), FileName: name, MimeType: mime, Kind: kind,
		Message: TalkMessage{ID: message, Chat: "c1", ChatName: "Dana", From: "dana", FromName: "Dana",
			SentAt: time.Date(2026, 11, 3, 10, 0, 0, 0, time.UTC), Caption: "look"}}
}

func deliver(t *testing.T, s *Store, f TalkFile, data []byte) Item {
	t.Helper()
	start, err := s.StartTalk(f)
	if err != nil {
		t.Fatal(err)
	}
	if start.Item != nil {
		return *start.Item
	}
	if start.Upload == nil {
		t.Fatalf("start = %+v", start)
	}
	at := start.Upload.Offset
	r, err := s.WriteTalkChunk(f.Sha256, at, f.Size, bytes.NewReader(data[at:]), f.Size-at)
	if err != nil || r.Item == nil {
		t.Fatalf("write = %+v, %v", r, err)
	}
	return *r.Item
}

func phoneUpload(t *testing.T, s *Store, data []byte, req UploadRequest) Item {
	t.Helper()
	req.Sha256, req.Size, req.Kind = shaOf(data), int64(len(data)), KindPhoto
	if req.UploadedBy == "" {
		req.UploadedBy = "S25"
	}
	start, err := s.StartUpload(req)
	if err != nil {
		t.Fatal(err)
	}
	if start.Existing != nil {
		return *start.Existing
	}
	r, err := s.WriteChunk(req.Sha256, 0, req.Size, bytes.NewReader(data), req.Size)
	if err != nil || r.Item == nil {
		t.Fatalf("upload = %+v, %v", r, err)
	}
	return *r.Item
}

func count(s *Store) (n int) {
	s.Range(func(Item) { n++ })
	return n
}

func onDisk(t *testing.T, root string) (files []string) {
	t.Helper()
	filepath.WalkDir(filepath.Join(root, "media"), func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() && !strings.HasSuffix(p, ".json") {
			files = append(files, filepath.Base(p))
		}
		return nil
	})
	return files
}

func TestTalkFilesAreKeptInTheirOwnCollection(t *testing.T) {
	s, root := talkStore(t, false)
	// A name that would be a screenshot's or WhatsApp's from a phone.
	for i, name := range []string{"Screenshot_20240301_030715_Bumble.webp", "IMG-20230115-WA0012.webp"} {
		data := []byte("picture" + name)
		item := deliver(t, s, talkFile(data, name, string(rune('a'+i))), data)
		if *item.Sidecar.Facts.Source != SourceTalk {
			t.Errorf("%s: source %s", name, *item.Sidecar.Facts.Source)
		}
	}
	voice := []byte("voice")
	item := deliver(t, s, talkFile(voice, "voice.opus", "v"), voice)
	if AudioCollectionOf(item.Sidecar.Facts) != AudioVoiceMessages {
		t.Errorf("a voice message is in %s", AudioCollectionOf(item.Sidecar.Facts))
	}
	if !strings.HasPrefix(item.Path, "media/2026/2026-11/") || !item.Sidecar.Facts.TakenAt.Equal(item.Sidecar.Talk.Messages[0].SentAt) {
		t.Errorf("filed at %s, taken %v", item.Path, item.Sidecar.Facts.TakenAt)
	}
	// Read back from disk as it was.
	again := openTalkStore(t, root, false)
	got, ok := again.TalkItem(shaOf(voice))
	if !ok || got.Sidecar.Talk.Messages[0].Caption != "look" {
		t.Errorf("after opening again: %+v", got)
	}
}

func TestTalkMustBringTheBytesOfAFileThatIsHere(t *testing.T) {
	s, _ := talkStore(t, false)
	data := []byte("the user's own photo")
	phoneUpload(t, s, data, UploadRequest{FileName: "a.webp"})
	f := talkFile(data, "a.webp", "m1")
	start, err := s.StartTalk(f)
	if err != nil || start.Item != nil || start.Upload == nil {
		t.Fatalf("a sha256 alone: %+v, %v", start, err)
	}
	if _, ok := s.TalkItem(f.Sha256); ok {
		t.Fatal("Talk can read a file it only named")
	}
	item := deliver(t, s, f, data)
	if count(s) != 1 || item.Sidecar.Facts.FromTalk() || len(item.Sidecar.Talk.Messages) != 1 {
		t.Fatalf("kept %d files, %+v", count(s), item.Sidecar)
	}
	// Sent again in another chat: no bytes, one more message; the same message twice is one.
	f.Message.ID = "m2"
	for range 2 {
		if start, err = s.StartTalk(f); err != nil || start.Item == nil {
			t.Fatalf("again: %+v, %v", start, err)
		}
	}
	if n := len(start.Item.Sidecar.Talk.Messages); n != 2 {
		t.Fatalf("%d messages", n)
	}
	// Bytes that aren't the ones named.
	bad := talkFile([]byte("abc"), "b.webp", "m3")
	if _, err := s.StartTalk(bad); err != nil {
		t.Fatal(err)
	}
	if _, err := s.WriteTalkChunk(bad.Sha256, 0, 3, strings.NewReader("abd"), 3); err != ErrHashMismatch {
		t.Fatalf("damaged bytes: %v", err)
	}
}

func TestATalkDeliveryGoesOnWhereItStopped(t *testing.T) {
	s, _ := talkStore(t, false)
	data := []byte("0123456789")
	f := talkFile(data, "a.webp", "m1")
	if _, err := s.StartTalk(f); err != nil {
		t.Fatal(err)
	}
	if r, err := s.WriteTalkChunk(f.Sha256, 0, 10, io.LimitReader(bytes.NewReader(data), 4), 10); err == nil || r.Offset != 4 {
		t.Fatalf("broken off: %+v, %v", r, err)
	}
	start, err := s.StartTalk(f)
	if err != nil || start.Upload.Offset != 4 {
		t.Fatalf("goes on from %+v, %v", start.Upload, err)
	}
	deliver(t, s, f, data)
	if left, _ := os.ReadDir(s.talkDir()); len(left) != 0 {
		t.Fatalf("left behind: %v", left)
	}
}

func TestAnOriginalTakesTheTalkPreviewsPlace(t *testing.T) {
	original, preview := []byte("the original, large"), []byte("preview")
	private := func(s *Store, sha string) {
		if _, err := s.SetPrivate([]string{sha}, true, "S25"); err != nil {
			t.Fatal(err)
		}
	}
	for _, from := range []string{"phone", "talk"} {
		t.Run("preview first, original from "+from, func(t *testing.T) {
			s, root := talkStore(t, true)
			p := talkFile(preview, "beach.webp", "m1")
			p.PreviewOf = &TalkOriginal{Sha256: shaOf(original), Size: int64(len(original)), FileName: "beach.webp"}
			deliver(t, s, p, preview)
			private(s, p.Sha256)
			var kept Item
			if from == "phone" {
				kept = phoneUpload(t, s, original, UploadRequest{FileName: "beach.webp"})
			} else {
				kept = deliver(t, s, talkFile(original, "beach.webp", "m1"), original)
			}
			check := func(s *Store) {
				t.Helper()
				if count(s) != 1 {
					t.Fatalf("%d files", count(s))
				}
				for _, sha := range []string{shaOf(original), p.Sha256} {
					if item, ok := s.Find(sha); !ok || item.Sha256() != shaOf(original) {
						t.Fatalf("%s is answered as %+v", sha, item)
					}
				}
				if item, ok := s.TalkItem(p.Sha256); !ok || len(item.Sidecar.Talk.Messages) != 1 || !item.Sidecar.IsPrivate() {
					t.Fatalf("Talk reads its preview as %+v", item.Sidecar)
				}
			}
			check(s)
			if kept.Sidecar.Facts.FromTalk() != (from == "talk") {
				t.Errorf("uploaded by %s", kept.Sidecar.Facts.UploadedBy)
			}
			// The preview's file waits until the copies have the original, also after a restart.
			s.DeleteReplaced(t.Context(), func(Item) bool { return false })
			if n := len(onDisk(t, root)); n != 2 {
				t.Fatalf("%d files on disk before the copies have it", n)
			}
			s = openTalkStore(t, root, true)
			check(s)
			s.DeleteReplaced(t.Context(), func(Item) bool { return true })
			if files := onDisk(t, root); len(files) != 1 {
				t.Fatalf("on disk: %v", files)
			}
			check(s)
			check(openTalkStore(t, root, true))
		})
	}
	t.Run("original first", func(t *testing.T) {
		s, root := talkStore(t, true)
		phoneUpload(t, s, original, UploadRequest{FileName: "beach.webp"})
		p := talkFile(preview, "beach.webp", "m1")
		p.PreviewOf = &TalkOriginal{Sha256: shaOf(original)}
		item := deliver(t, s, p, preview)
		if count(s) != 1 || item.Sha256() != shaOf(original) || len(onDisk(t, root)) != 1 {
			t.Fatalf("kept %v", onDisk(t, root))
		}
		// The preview saved to the phone's gallery isn't uploaded again either.
		if m := s.Missing([]string{p.Sha256}); len(m) != 0 {
			t.Errorf("missing %v", m)
		}
	})
	t.Run("another picture under its name", func(t *testing.T) {
		s, _ := talkStore(t, false)
		phoneUpload(t, s, original, UploadRequest{FileName: "beach.webp"})
		p := talkFile(preview, "beach.webp", "m1")
		p.PreviewOf = &TalkOriginal{Sha256: shaOf(original)}
		if item := deliver(t, s, p, preview); count(s) != 2 || item.Sha256() != p.Sha256 {
			t.Fatalf("%d files kept", count(s))
		}
	})
}

func TestAPhotoAndItWithoutItsLocationAreOne(t *testing.T) {
	whole, shared := []byte("a photo at 32.08,34.78"), []byte("a photo at 00.00,00.00")
	without := &WithoutLocation{Sha256: shaOf(shared), Size: int64(len(shared))}
	// Alike says no throughout: what the phone says is enough.
	t.Run("Talk first", func(t *testing.T) {
		s, _ := talkStore(t, false)
		deliver(t, s, talkFile(shared, "a.webp", "m1"), shared)
		item := phoneUpload(t, s, whole, UploadRequest{FileName: "a.webp", WithoutLocation: without})
		if count(s) != 1 || len(item.Sidecar.Talk.Messages) != 1 || item.Sidecar.Facts.FromTalk() {
			t.Fatalf("%d files, %+v", count(s), item.Sidecar)
		}
	})
	t.Run("backup first", func(t *testing.T) {
		s, _ := talkStore(t, false)
		phoneUpload(t, s, whole, UploadRequest{FileName: "a.webp", WithoutLocation: without})
		if item := deliver(t, s, talkFile(shared, "a.webp", "m1"), shared); count(s) != 1 || item.Sha256() != shaOf(whole) {
			t.Fatalf("%d files", count(s))
		}
	})
	t.Run("the phone says so later", func(t *testing.T) {
		s, _ := talkStore(t, false)
		phoneUpload(t, s, whole, UploadRequest{FileName: "a.webp"})
		deliver(t, s, talkFile(shared, "a.webp", "m1"), shared)
		if count(s) != 2 {
			t.Fatalf("%d files before", count(s))
		}
		phoneUpload(t, s, whole, UploadRequest{FileName: "a.webp", WithoutLocation: without})
		if count(s) != 1 {
			t.Fatalf("%d files after", count(s))
		}
	})
	t.Run("an old backup, by its name, size and picture", func(t *testing.T) {
		s, _ := talkStore(t, true)
		phoneUpload(t, s, whole, UploadRequest{FileName: "a.webp"})
		deliver(t, s, talkFile(shared, "A.webp", "m1"), shared)
		if count(s) != 1 {
			t.Fatalf("%d files", count(s))
		}
	})
}

func TestAPhoneThatHasATalkFileMakesItItsOwn(t *testing.T) {
	s, _ := talkStore(t, false)
	data := []byte("a photo")
	sha := shaOf(data)
	deliver(t, s, talkFile(data, "20250928_211937.webp", "m1"), data)
	if m := s.Missing([]string{sha}); len(m) != 1 {
		t.Fatal("the phone isn't asked for its photo")
	}
	taken := time.Date(2025, 9, 28, 18, 19, 37, 0, time.UTC)
	source := "camera"
	item := phoneUpload(t, s, data, UploadRequest{FileName: "20250928_211937.webp", TakenAt: &taken, Source: &source})
	f := item.Sidecar.Facts
	if *f.Source != SourceCamera || !f.TakenAt.Equal(taken) || f.UploadedBy != "S25" || len(item.Sidecar.Talk.Messages) != 1 {
		t.Fatalf("facts = %+v", f)
	}
	if m := s.Missing([]string{sha}); len(m) != 0 || count(s) != 1 {
		t.Fatalf("still missing %v, %d files", m, count(s))
	}
}
