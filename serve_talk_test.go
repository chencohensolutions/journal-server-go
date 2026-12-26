package main

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/journal/server-go/auth"
	"github.com/journal/server-go/media"
	"github.com/journal/server-go/talk"
)

func talkInviteCode(t *testing.T, env *testEnv, phone *http.Client) string {
	t.Helper()
	invite := gqlData[struct{ Link, Code string }](t, env.graphql(t, phone, `mutation { talkInvite { link code expiresAt } }`, nil), "talkInvite")
	link, err := url.Parse(invite.Link)
	if err != nil || link.Scheme != "ptt" || link.Host != "journal" || link.Query().Get("code") != invite.Code ||
		link.Query().Get("user") != "hen" || link.Query().Get("id") == "" || link.Query().Get("address") != env.server.URL {
		t.Fatalf("link = %s", invite.Link)
	}
	return invite.Code
}

func talkCSR(t *testing.T) (*ecdsa.PrivateKey, []byte) {
	t.Helper()
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	csr, err := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{Subject: pkix.Name{CommonName: "talk"}}, key)
	if err != nil {
		t.Fatal(err)
	}
	return key, csr
}

// talkCall sends v as JSON and reads the answer into out.
func talkCall(t *testing.T, env *testEnv, client *http.Client, method, path string, v, out any) int {
	t.Helper()
	body, _ := json.Marshal(v)
	req, _ := http.NewRequest(method, env.server.URL+path, bytes.NewReader(body))
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	if out != nil && resp.StatusCode == http.StatusOK {
		if err := json.Unmarshal(data, out); err != nil {
			t.Fatalf("%s: %v", data, err)
		}
	}
	return resp.StatusCode
}

// connectTalk is a Talk server connected to hen's data folder.
func connectTalk(t *testing.T, env *testEnv, phone *http.Client) *http.Client {
	t.Helper()
	key, csr := talkCSR(t)
	var enrolled talk.Enrolled
	if status := talkCall(t, env, env.client(nil), "POST", "/talk/enroll",
		talk.EnrollRequest{Code: talkInviteCode(t, env, phone), CSR: csr, Name: "hen on Talk"}, &enrolled); status != 200 || enrolled.Owner != "hen" {
		t.Fatalf("enroll: %d %+v", status, enrolled)
	}
	return env.client(&tls.Certificate{Certificate: [][]byte{enrolled.Certificate}, PrivateKey: key})
}

func talkDeliver(t *testing.T, env *testEnv, client *http.Client, file media.TalkFile, data []byte) {
	t.Helper()
	var started talk.Started
	if status := talkCall(t, env, client, "POST", "/talk/files", file, &started); status != 200 {
		t.Fatalf("start: %d", status)
	}
	if started.Kept {
		return
	}
	req, _ := http.NewRequest("PUT", env.server.URL+"/talk/files/"+file.Sha256, bytes.NewReader(data[started.Offset:]))
	req.Header.Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", started.Offset, len(data)-1, len(data)))
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("put: %d", resp.StatusCode)
	}
}

func talkTestFile(data []byte, name, mime string, kind media.Kind) media.TalkFile {
	return media.TalkFile{Sha256: sha256Hex(data), Size: int64(len(data)), FileName: name, MimeType: mime, Kind: kind,
		Message: media.TalkMessage{ID: "m-" + name, Chat: "dana", ChatName: "Dana", From: "dana", FromName: "Dana", SentAt: time.Now().UTC()}}
}

func TestATalkAccountIsConnectedAndKept(t *testing.T) {
	env := newTestEnv(t)
	phone := env.enrolledClient(t)
	server := connectTalk(t, env, phone)

	// The pass reaches /talk/ and nothing else, and a phone's certificate doesn't reach /talk/.
	if resp := env.graphql(t, server, `{ storageUsage { photos } }`, nil); resp.Status != http.StatusUnauthorized {
		t.Errorf("a Talk server's certificate on /query: %d", resp.Status)
	}
	for name, client := range map[string]*http.Client{"a phone": phone, "nobody": env.client(nil)} {
		if status := talkCall(t, env, client, "GET", "/talk/status", nil, nil); status != http.StatusUnauthorized {
			t.Errorf("/talk/status for %s: %d", name, status)
		}
	}

	own := []byte("the user's own photo, which Talk never sent")
	env.uploadPhoto(t, phone, own, "own.jpg")
	if status := talkCall(t, env, server, "GET", "/talk/files/"+sha256Hex(own), nil, nil); status != http.StatusNotFound {
		t.Errorf("Talk reads the user's own photo: %d", status)
	}
	if status := talkCall(t, env, server, "GET", "/media/"+sha256Hex(own), nil, nil); status != http.StatusUnauthorized {
		t.Errorf("Talk on /media: %d", status)
	}

	data := []byte("a picture from Talk")
	talkDeliver(t, env, server, talkTestFile(data, "beach.webp", "image/webp", media.KindPhoto), data)
	resp, err := server.Get(env.server.URL + "/talk/files/" + sha256Hex(data))
	if err != nil {
		t.Fatal(err)
	}
	got, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if !bytes.Equal(got, data) {
		t.Errorf("read back %q", got)
	}
	type link struct {
		Name  string
		Files int
	}
	if l := gqlData[*link](t, env.graphql(t, phone, `{ talkLink { name files lastAddedAt } }`, nil), "talkLink"); l == nil || l.Name != "hen on Talk" || l.Files != 1 {
		t.Errorf("talkLink = %+v", l)
	}
	feed := env.graphql(t, phone, `{ changes { changes { media { sha256 source } } } serverInfo { talk } }`, nil)
	if !strings.Contains(string(feed.Data["changes"]), `"source":"folder:talk"`) || !strings.Contains(string(feed.Data["serverInfo"]), "true") {
		t.Errorf("feed = %s %+v", feed.Data["changes"], feed.Errors)
	}

	// A new pass for the same account; the old one works until the new is used.
	key, csr := talkCSR(t)
	var renewed talk.Enrolled
	if status := talkCall(t, env, server, "POST", "/talk/renew", talk.EnrollRequest{CSR: csr}, &renewed); status != 200 {
		t.Fatalf("renew: %d", status)
	}
	next := env.client(&tls.Certificate{Certificate: [][]byte{renewed.Certificate}, PrivateKey: key})
	var status talk.Status
	for _, step := range []struct {
		client *http.Client
		want   int
	}{{server, 200}, {next, 200}, {server, 401}} {
		if got := talkCall(t, env, step.client, "GET", "/talk/status", nil, &status); got != step.want {
			t.Fatalf("status %d, not %d", got, step.want)
		}
	}
	if status.Files != 1 || status.Owner != "hen" {
		t.Errorf("status = %+v", status)
	}

	if !gqlData[bool](t, env.graphql(t, phone, `mutation { disconnectTalk }`, nil), "disconnectTalk") {
		t.Error("nothing to disconnect")
	}
	if got := talkCall(t, env, next, "GET", "/talk/status", nil, nil); got != http.StatusUnauthorized {
		t.Errorf("after disconnecting: %d", got)
	}
	if l := gqlData[*link](t, env.graphql(t, phone, `{ talkLink { name files } }`, nil), "talkLink"); l != nil {
		t.Errorf("talkLink = %+v", l)
	}
	if env.library.Store("hen").Usage(media.View{}).Photos != 2 {
		t.Error("what Talk delivered is gone")
	}
}

func TestATalkInviteWorksOnce(t *testing.T) {
	env := newTestEnv(t)
	phone := env.enrolledClient(t)
	code := talkInviteCode(t, env, phone)
	_, csr := talkCSR(t)
	enroll := func(code string) int {
		return talkCall(t, env, env.client(nil), "POST", "/talk/enroll", talk.EnrollRequest{Code: code, CSR: csr}, nil)
	}
	if got := enroll(code); got != 200 {
		t.Fatalf("first use: %d", got)
	}
	if got := enroll(code); got != http.StatusForbidden {
		t.Fatalf("second use: %d", got)
	}
	// A device's code isn't a Talk server's, nor the other way round.
	device, _ := env.enrollment.Codes.Create("hen")
	if got := enroll(device); got != http.StatusForbidden {
		t.Fatalf("a device's code: %d", got)
	}
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if r := env.enroll(t, talkInviteCode(t, env, phone), key); r.Reason != "INVALID_CODE" {
		t.Fatalf("a Talk code for a device: %+v", r)
	}
	for range 5 {
		enroll("AAAA-AAAA")
	}
	if got := enroll(code); got != http.StatusTooManyRequests {
		t.Fatalf("after many wrong codes: %d", got)
	}
	// Another Talk account takes the first one's place.
	other := newTestEnv(t)
	phone = other.enrolledClient(t)
	first, second := connectTalk(t, other, phone), connectTalk(t, other, phone)
	if a, b := talkCall(t, other, first, "GET", "/talk/status", nil, nil), talkCall(t, other, second, "GET", "/talk/status", nil, nil); a != 401 || b != 200 {
		t.Fatalf("the first %d, the second %d", a, b)
	}
}

// ffmpegFile is a made file: 640×480 test pictures scaled to size, as name's kind.
func ffmpegFile(t *testing.T, name, source, size string, args ...string) []byte {
	t.Helper()
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("no ffmpeg")
	}
	out := filepath.Join(t.TempDir(), name)
	all := append([]string{"-loglevel", "error", "-f", "lavfi", "-i", source, "-vf", "scale=" + size}, append(args, out)...)
	if msg, err := exec.Command("ffmpeg", all...).CombinedOutput(); err != nil {
		t.Skipf("ffmpeg can't make %s: %s", name, msg)
	}
	data, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// With real pictures: a preview gives way to the original it was made from, whichever comes first, and not to another
// picture its message names; the phone and the copies are told.
func TestARealPreviewGivesWayToItsOriginal(t *testing.T) {
	copyFolder := t.TempDir()
	env := newTestEnv(t, func(c *auth.AppConfig) {
		c.Users[0].Copies = []auth.CopyConfig{{Folder: copyFolder, At: "03:00"}}
	})
	store := env.library.Store("hen")
	phone := env.enrolledClient(t)
	server := connectTalk(t, env, phone)
	const pattern, other = "testsrc2=s=1280x960:d=2:r=10", "mandelbrot=s=1280x960:r=10"
	ms := int64(2000)
	for _, c := range []struct {
		name, preview, mime string
		kind                media.Kind
		original, small     []byte
	}{
		{"beach.png", "beach.jpg", "image/jpeg", media.KindPhoto, ffmpegFile(t, "a.png", pattern, "1280:960", "-frames:v", "1"),
			ffmpegFile(t, "p.jpg", pattern, "640:480", "-frames:v", "1", "-q:v", "6")},
		{"party.mp4", "party.mp4", "video/mp4", media.KindVideo, ffmpegFile(t, "a.mp4", pattern, "1280:960", "-t", "2", "-pix_fmt", "yuv420p"),
			ffmpegFile(t, "p.mp4", pattern, "640:480", "-t", "2", "-pix_fmt", "yuv420p", "-b:v", "300k")},
	} {
		if c.kind == media.KindPhoto {
			if _, _, err := media.FindVips(""); err != nil {
				continue
			}
		}
		preview := talkTestFile(c.small, c.preview, c.mime, c.kind)
		preview.PreviewOf = &media.TalkOriginal{Sha256: sha256Hex(c.original), Size: int64(len(c.original)), FileName: c.name}
		preview.DurationMs = &ms
		talkDeliver(t, env, server, preview, c.small)
		if _, ok := store.TalkItem(preview.Sha256); !ok {
			t.Fatalf("%s isn't kept", c.preview)
		}
		env.copiers[0].Run(context.Background())
		original := talkTestFile(c.original, c.name, "image/png", c.kind)
		original.MimeType = map[media.Kind]string{media.KindPhoto: "image/png", media.KindVideo: "video/mp4"}[c.kind]
		original.DurationMs = &ms
		talkDeliver(t, env, server, original, c.original)
		item, ok := store.TalkItem(preview.Sha256)
		if !ok || item.Sha256() != original.Sha256 {
			t.Fatalf("%s's preview didn't give way: %+v", c.name, item)
		}
		feed := env.graphql(t, phone, `{ changes { changes { path deleted } } }`, nil)
		if !strings.Contains(string(feed.Data["changes"]), fmt.Sprintf(`{"path":"media/%s","deleted":true}`, preview.Sha256)) {
			t.Errorf("the phone isn't told the preview is gone: %s", feed.Data["changes"])
		}
		// Its file goes from the data folder once the copy has the original, and from the copy in the same pass.
		old := item.Sidecar.Talk.Replaced[0].Path
		there := func(root string) bool {
			_, err := os.Stat(filepath.Join(root, filepath.FromSlash(old)))
			return err == nil
		}
		deleteReplaced(context.Background(), env.library, env.copiers)
		if !there(env.dataFolder) || !there(copyFolder) {
			t.Fatal("the preview was deleted before the copy had the original")
		}
		if pass := env.copiers[0].Run(context.Background()); pass.Err != nil || pass.Failed != 0 || pass.Dropped != 1 {
			t.Fatalf("pass = %+v", pass)
		}
		deleteReplaced(context.Background(), env.library, env.copiers)
		if there(env.dataFolder) || there(copyFolder) {
			t.Fatal("the preview's file is still there")
		}
	}
	// A message that names another picture's original loses nothing.
	wrong := ffmpegFile(t, "w.mp4", other, "640:480", "-t", "2", "-pix_fmt", "yuv420p")
	file := talkTestFile(wrong, "party.mp4", "video/mp4", media.KindVideo)
	party := ffmpegFile(t, "a.mp4", pattern, "1280:960", "-t", "2", "-pix_fmt", "yuv420p")
	file.PreviewOf, file.DurationMs = &media.TalkOriginal{Sha256: sha256Hex(party)}, &ms
	talkDeliver(t, env, server, file, wrong)
	if item, ok := store.TalkItem(file.Sha256); !ok || item.Sha256() != file.Sha256 {
		t.Fatalf("another picture was taken for the original: %+v", item)
	}
}

// withPlace is the JPEG XL codestream jxl in a container, as Talk makes one, whose EXIF says it was taken at
// 32°5'7" N, 34°46'54" E by a "samsung" "SM-S931B".
func withPlace(jxl []byte) []byte {
	be := binary.BigEndian
	entry := func(tag, typ uint16, count uint32, value []byte) []byte {
		b := be.AppendUint32(be.AppendUint16(be.AppendUint16(nil, tag), typ), count)
		return append(b, append(value, make([]byte, 4-len(value))...)...)
	}
	u32 := func(v ...uint32) (b []byte) {
		for _, n := range v {
			b = be.AppendUint32(b, n)
		}
		return b
	}
	table := func(entries ...[]byte) []byte {
		return append(append(be.AppendUint16(nil, uint16(len(entries))), bytes.Join(entries, nil)...), 0, 0, 0, 0)
	}
	// The first table at 8 (3 entries, 42 bytes), its words at 50, the place's table at 68 (4 entries, 54 bytes), its numbers at 122.
	tiff := append([]byte("MM\x00\x2a"), u32(8)...)
	tiff = append(tiff, table(entry(0x010F, 2, 8, u32(50)), entry(0x0110, 2, 9, u32(58)), entry(0x8825, 4, 1, u32(68)))...)
	tiff = append(tiff, "samsung\x00SM-S931B\x00\x00"...)
	tiff = append(tiff, table(entry(1, 2, 2, []byte("N")), entry(2, 5, 3, u32(122)), entry(3, 2, 2, []byte("E")), entry(4, 5, 3, u32(146)))...)
	tiff = append(tiff, u32(32, 1, 5, 1, 7, 1, 34, 1, 46, 1, 54, 1)...)
	box := func(name string, data ...[]byte) []byte {
		all := bytes.Join(data, nil)
		return append(append(u32(uint32(len(all)+8)), name...), all...)
	}
	return slices.Concat(box("JXL ", []byte("\r\n\x87\n")), box("ftyp", []byte("jxl \x00\x00\x00\x00jxl ")),
		box("Exif", u32(0), tiff), box("jxlc", jxl))
}

// Talk's previews carry their original's EXIF, and its clips the place: Journal reads where from the file itself, and
// an original that comes without its place keeps the preview's.
func TestATalkFileSaysWhereItWasTaken(t *testing.T) {
	env := newTestEnv(t)
	store := env.library.Store("hen")
	server := connectTalk(t, env, env.enrolledClient(t))
	near := func(name string, item media.Item) {
		t.Helper()
		if p := item.Sidecar.Facts.Location; p == nil || math.Abs(p.Lat-32.0853) > 0.001 || math.Abs(p.Lon-34.7817) > 0.001 {
			t.Errorf("%s was taken at %+v", name, p)
		}
	}
	ms := int64(1000)
	const pattern = "testsrc2=s=640x480:d=1:r=10"
	clip := ffmpegFile(t, "c.mp4", pattern, "640:480", "-t", "1", "-pix_fmt", "yuv420p", "-metadata", "location=+32.0853+034.7817/")
	whole := ffmpegFile(t, "o.mp4", pattern, "1280:960", "-t", "1", "-pix_fmt", "yuv420p")
	video := talkTestFile(clip, "party.mp4", "video/mp4", media.KindVideo)
	video.DurationMs, video.PreviewOf = &ms, &media.TalkOriginal{Sha256: sha256Hex(whole), Size: int64(len(whole)), FileName: "party.mp4"}
	talkDeliver(t, env, server, video, clip)
	item, _ := store.TalkItem(video.Sha256)
	near("the clip", item)
	original := talkTestFile(whole, "party.mp4", "video/mp4", media.KindVideo)
	original.DurationMs = &ms
	talkDeliver(t, env, server, original, whole)
	if item, _ = store.TalkItem(video.Sha256); item.Sha256() != original.Sha256 {
		t.Fatal("the original didn't take the clip's place")
	}
	near("the original", item)

	vips, err := exec.LookPath("vips")
	if err != nil {
		t.Skip("no vips")
	}
	dir := t.TempDir()
	in, out := filepath.Join(dir, "p.jpg"), filepath.Join(dir, "p.jxl")
	if err := os.WriteFile(in, ffmpegFile(t, "p.jpg", pattern, "640:480", "-frames:v", "1"), 0o644); err != nil {
		t.Fatal(err)
	}
	if msg, err := exec.Command(vips, "copy", in, out).CombinedOutput(); err != nil {
		t.Skipf("vips can't make a JPEG XL: %s", msg)
	}
	jxl, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(jxl, []byte("\xff\x0a")) {
		t.Skip("vips made a container")
	}
	jxl = withPlace(jxl)
	photo := talkTestFile(jxl, "beach.jxl", "image/jxl", media.KindPhoto)
	talkDeliver(t, env, server, photo, jxl)
	item, _ = store.TalkItem(photo.Sha256)
	near("the preview", item)
	if c := item.Sidecar.Facts.Camera; c == nil || c.Model != "SM-S931B" || *item.Sidecar.Facts.Source != media.SourceTalk {
		t.Errorf("camera %+v, source %v", c, item.Sidecar.Facts.Source)
	}
}

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}
