# Talk's backup

A user's Talk account (`../../push-to-talk-server-go`, `../../push-to-talk-kmp`) can be kept in their Journal data folder:
every picture, video and voice message they send or receive, readable here and never deleted, with no key to keep (the
owner's choice, Dec 25, 2026). The two servers stay two programs. The Talk server delivers; this server takes only what a
user let in, and gives back only what was delivered.

Not built yet: chats' texts, pushes and saved calls, restoring a Talk account, and showing chats in the Journal apps.

## Connecting

1. The user says yes in the Journal app, which calls `talkInvite`. The answer is a link,
   `ptt://journal?code=…&id=…&key=…&address=…&user=…`, opened in the Talk app on the same phone or shown as a QR code.
   Its code is an enrollment code ([authentication.md](authentication.md)): 8 characters, single use, 10 minutes, only its
   hash kept in memory. It is of a kind of its own: it enrolls no device, and a device's code connects no Talk server.
2. The Talk app gives the link to its server, which checks this server's key against `id` and trades the code and a
   certificate request for a client certificate (`POST /talk/enroll`, rate limited as enrollment is).
3. The certificate (OU `journal-talk`, the user as its O) reaches only `/talk/`, for that user. `/query`, `/upload`,
   `/media`, `/index` and `/peer/` refuse it, and `/talk/` refuses a phone's. It lasts 365 days and is renewed with
   `POST /talk/renew`; the one before works until the new one is first used.

Connected accounts are in `talk.json` (`talk_file`), beside `devices.json`. A user has one at a time: connecting another
refuses the first from then on. `talkLink` shows it and `disconnectTalk` takes the pass back; the Talk server may also
give it up (`DELETE /talk/link`). What was delivered stays either way.

## The API

| Request | What it does |
| --- | --- |
| `POST /talk/enroll` | `{code, csr, name}` → `{owner, certificate, expiresAt, discovery}` |
| `POST /talk/renew` | `{csr}` → the same |
| `GET /talk/status` | `{owner, files, freeBytes, expiresAt, discovery}` |
| `DELETE /talk/link` | Disconnects |
| `POST /talk/files` | Names a file and the message it was in (`media.TalkFile`) → `{kept}`, or `{offset, chunkSize}` to send it, or `{rejected}` (`NO_SPACE`, `TOO_LARGE`) |
| `PUT /talk/files/{sha256}` | One piece, with the answers of `PUT /upload/{sha256}` ([media.md](media.md)); 201 once it is kept |
| `GET /talk/files/{sha256}` | A delivered file, with Range. `Journal-Sha256` names the file answered, another when an original took its place |

A file counts as kept only once `kept` or 201 came back; the Talk server asks again until then. Unfinished deliveries wait
7 days in `.cache/talk/`, apart from the phones' uploads.

**Naming a sha256 gets nothing.** A file that is here already, but that Talk never brought, is asked for whole all the same,
and the bytes are dropped once they match. So a Talk server can't learn what the user has, nor read a file it doesn't
hold itself.

## In the data folder

A delivered file is an original like any other, in its month's folder by when it was taken (when it was sent, if Talk
doesn't know), with `uploadedBy` `talk-server` and the source `folder:talk` whatever its name: a collection of its own,
which can be hidden. A voice message is with the voice messages, hidden until shown as they are. The sidecar's `talk` says
which messages it was in:

```json
"talk": {
  "messages": [{ "id": "…", "chat": "…", "chatName": "Dana", "from": "…", "fromName": "Dana", "sentAt": "…", "caption": "look" }],
  "delivered": ["<sha256>"],
  "previewOf": { "sha256": "…", "size": 5123456, "fileName": "20261103_120000.jpg" },
  "replaced": [{ "sha256": "…", "size": 412345, "path": "media/2026/2026-11/20261103_120000.jxl" }],
  "setAt": "…"
}
```

Where it was taken and with what camera are read from the file itself (`media/location.go`, `media/camera.go`), as for an
import: a photo's EXIF, also in a JPEG XL preview's `Exif` box (`media/tiffexif.go`; libvips doesn't show that one), and a
video's place. When an original without a place takes a preview's place, it keeps the place the preview had.

## One file of each thing

Whichever of Talk and the phone's backup comes first, one file is kept (`media/talk.go`):

- **The same bytes**: the message is added to the file that is here. When Talk brought it and a phone then has it too,
  `missingMedia` lists it, and `startUpload` answers `MediaExists` without a byte sent and makes it the phone's: its
  source, folder, date and place, out of the Talk collection.
- **A preview and its original**: Talk sends previews of pictures and videos, whose messages name the original's sha256. The
  original, from Talk or from a phone, takes the preview's place, with its messages and what the user chose or wrote about
  it (private, tucked away, notes). A preview that comes after its original isn't kept.
- **A photo without its location**: Android takes the location out of a file it gives another app, so Talk's bytes differ
  from the backup's. The phone sends both sha256s (`StartUploadInput.withoutLocation`, `facts.withoutLocation`), and the
  whole photo takes the other's place. A phone may say so later of a file that is here, by calling `startUpload` again.
- **An older backup, without the second sha256**: files of one name whose sizes differ by at most 64 KB are compared.

The sha256 in a message is a claim of whoever sent it. So a preview gives way only when the two also look alike
(`Previews.Alike`): the same shape, and nearly the same picture at 48×48 in grey; for videos the same length and first
frame. Only what the user's own phone says needs no comparing. **When it can't be told, both are kept**: a crop, an edit, a
plain black first frame, or no libvips or ffmpeg. `journal-server import` doesn't compare: a preview stays beside an
original it brings.

A replaced file leaves the index at once (`Store.Find` answers its sha256 with the one that took its place, and the change
feed sends it as deleted), but **its file is deleted only later**: hourly, once the other was read back whole from this disk
and every copy of the data folder has it (`Store.DeleteReplaced`, `Copier.Holds`). A copy that can't be reached is waited
for. The copy deletes it too, once its own file is whole ([copies.md](copies.md)). A stop at any moment leaves either both
files, one of them out of the index, or only the new one.

An older server: one from before this ignores `talk` and shows a replaced file that isn't
deleted yet as a file of its own; nothing is lost.

## Code

- `talk/`: `registry.go` (`talk.json`), `host.go` (invites, the API and `Mount`). `talkbackup.go`: the links, the public
  API's service, the hourly deleting. `graph/schema/talk.graphql`. `serverInfo.talk` tells the apps.
- `media/talk.go`: delivering, one file of each thing, deleting what was replaced. `media/alike.go`: the comparing.
- Tests: `serve_talk_test.go` (through the server, with real pictures where ffmpeg and libvips are), `media/talk_test.go`.
