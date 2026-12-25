# Media: storage and upload

Devices upload originals to the server, which keeps them byte for byte in the user's **data folder**
as plain files. The files are the truth: the index in memory is rebuilt from the sidecars every
time the server starts, so the folder alone is a complete copy, on Windows, macOS or Linux.

Reading every sidecar takes minutes on a spinning disk (one seek each), so what was read is kept in
`.cache/index.json`, folder by folder, with each folder's modified time. On start only folders whose time has
changed are read again. Adding, removing or renaming a file changes its folder's time, and every write the server
and scripts make ends in a rename, so nothing they do is missed. A sidecar edited **in place by hand** is not
noticed: delete `.cache/index.json` and the next start reads everything.

The server keeps the cache up to date while it runs, so a restart reads only what changed since:
- every hour, catching the scripts' imports too;
- whenever it has written into the data folder itself, at most 5 minutes later, and after each run of the reader.
  The nudity scan rewrites a sidecar for every file it reads, which used to make the next start read much of the
  library again;
- when it is stopped with Ctrl+C. It then finishes the file being read, saves the cache and exits; a second
  Ctrl+C exits at once.

Built so far: upload (resumable, deduplicated by sha256), downloading or streaming originals, verifying an
original before a device deletes its copy, and photo previews at the exact size the client asks for, video posters, the change feed for media, and
search by what photos show. **Not built
yet:** stories and notes in the change feed, and the story trash. The server runs on **macOS** for now
(previews need libvips: `brew install vips`); Windows comes later. To run it on Windows now, run
`go run ./scripts/bundle-vips` once in the server folder (from PowerShell or cmd: Git Bash's `tar` can't read its
Windows paths): the official Windows builds of libvips (WinGet, libvips.org) leave out the HEVC decoder and can't
read iPhone HEIC photos, so this copies MSYS2's build, with JPEG XL for Samsung's DNGs,
with only the DLLs it loads (about 130 MB), into `vips/`. The server uses `vips/bin` before the PATH, and the
folder can be moved along with the server. The agreed design is in
[journal-client-kmp/docs/design.md](../../journal-client-kmp/docs/design.md) ("Upload and sync").

## The data folder

Set per user in `config.json` as `data_folder`. Users without one can't upload.

```
<data_folder>/
  media/2026/2026-10/IMG_1234.HEIC          ← the original, never modified (a JPEG is kept as JPEG XL: below)
  media/2026/2026-10/IMG_1234.HEIC.json     ← its sidecar
  media/2026/2026-10/IMG_1234 (2).HEIC      ← a different file with the same name
  media/undated/…                           ← files the device sent no date for
  settings.json                             ← hidden collections (below)
  people.json                               ← the people the user named in face search (faces.md)
  cameras.json                              ← the user's marks on their cameras (Cameras, below)
  sound-folders.json                        ← the sound folders merged into calls or recordings (below)
  relabels/<UTC time>.tsv                   ← what each relabel changed, to undo it (Fixing sources)
  .cache/index.json                         ← what the last scan read, by folder (only a shortcut)
  .cache/uploads/<sha256>.partial           ← an upload in progress
  .cache/talk/<sha256>.partial, .json       ← a file on its way from Talk (talk.md)
  .cache/uploads/<sha256>.json              ← what the device declared for it
  .cache/previews/<sha[:2]>/<sha256>/1080x1440-cover.webp   ← previews made so far
  .cache/search/<model>.vectors             ← text search's vectors (search.md)
  .cache/faces/<model>.faces                ← the faces found in each file (faces.md)
  .cache/ocr/<model>.jsonl                  ← the text read in each photo (indexes.md)
  .cache/similar/<model>.vectors            ← DINOv2 vectors, for similar photos and duplicates (indexes.md)
  .cache/aesthetic/<model>.vectors          ← each file's aesthetic score (indexes.md)
  .cache/{nudity,faces,search}/<model>.failed.log  ← files those indexes could not read, one line each
  .cache/jxl/failed.tsv                     ← JPEGs journal-server jxl could not keep as JPEG XL (JPEG XL, below)
```

- The month folder is from `takenAt` in the photo's own local time (the offset the device sent).
- File names are made safe for every platform (`media/names.go`): no folders, no `<>:"/\|?*`, no
  Windows device names like `CON`, no trailing dots or spaces. A name already in the folder,
  **ignoring case**, gets ` (2)`, ` (3)`, …
- Each original is listed once. A second sidecar with the same sha256, or a sidecar whose original is
  gone, is logged and skipped (left on disk to look at).

### Sidecar (format 1)

```json
{
  "format": 1,
  "sha256": "9f2c…e1",
  "facts": {
    "fileName": "IMG_1234.HEIC",
    "kind": "photo",
    "mimeType": "image/heic",
    "size": 2345678,
    "takenAt": "2026-10-17T15:52:22+03:00",
    "width": 4032, "height": 3024,
    "durationMs": null,
    "location": { "lat": 32.0853, "lon": 34.7818 },
    "source": "camera",
    "sentFrom": "camera",
    "deviceFolder": "DCIM/Camera/",
    "camera": { "make": "samsung", "model": "SM-S931B" },
    "versionOf": null,
    "pairedWith": null,
    "uploadedAt": "2026-10-19T08:01:13Z",
    "uploadedBy": "Galaxy S25 (SM-S931B)"
  }
}
```

The device sends the facts (it already read them from MediaStore/PhotoKit); the server adds
`uploadedAt` and `uploadedBy` (the enrolled device's name). `versionOf` is set on an edit of a photo
(same device id, new content). `pairedWith` is set on a Live Photo's video (it names the photo) and on
a RAW (it names the JPEG). `source` is the file's kind, decided by the server's one rule (see
[Sources](#sources)). A file named like a screenshot (`Screenshot_20240301_030715_Bumble.jpg`,
`Screenshot_2015-07-18-03-54-57.png`) gets `"source": "screenshots"` whatever the device or folder said, and
`screenshotApp`, the app on screen, when the name has one (`"screenshotApp": "Bumble"`, also from `…_Bumble(1).jpg`
and `…_Bumble~20221117-191459.jpg`; `media.ScreenshotApp`). Sidecars written before Oct 27, 2026 have it as `app`,
which is still read (they aren't rewritten for the name); a sidecar rewritten since writes `screenshotApp` only. (An
older server reading a rewritten sidecar wouldn't see the app.) `camera` is the camera that took the file, as its
tags say (see [Cameras](#cameras)); absent without tags. `sentFrom` keeps the source exactly as the device (or the
import) gave it when the file arrived, written then and never changed, so nothing a device said is lost when the
server's rules change `source` (the rule, [Fixing sources](#fixing-sources)); it is absent when none was
sent, and on files placed before Oct 27, 2026, which get their old source there the first time it is corrected.
`deviceFolder` is where the file was on the device that uploaded it, as `startUpload`'s `folder` gave it (Android's
folder in shared storage, `"Pictures/Telegram/"`, or an iPhone's album; at most 500 characters): the device's own
evidence of its source, as `importedFrom` is the import's, so the server can tell the source again later. A `note` holds what the user wrote about the file in the apps (see [Notes](#notes)). `detected` holds what
models found in the file (see [Nudity scan](#nudity-scan)). Files brought in
by the import script have `"uploadedBy": "import"` and `importedFrom`, the path they were found at. `correctedAt`
is set when the server later corrects a fact clients show (see [Fixing sources](#fixing-sources)). `privacy` is
there once the user marked the file private (see [Private files](#private-files)), and `tucked` once they tucked it
away (see [Tucked away](#tucked-away)). `talk` says which Talk messages the file was in, and `withoutLocation` (in `facts`)
what the file is without its location, both for [Talk's backup](talk.md). `kind` is `photo`, `video` or
`audio`; a sound recording may have `call` and `encodedFrom` (see [Sound recordings](#sound-recordings)).

### Sources

A file's `source` is its kind: what it is and where it came from, with the ids the apps use (`MediaSource` in
journal-client-kmp). It is one of `camera`, `screenshots`, `received` (photos from a camera the user marked not
theirs, shown as "Sent to you"; see [Cameras](#cameras)), `call` and `recording` (sound recordings; see
[Sound folders](#sound-folders)) and `other`, or a folder kind: `folder:` and the folder's name **in lower case**
(`folder:whatsapp`, `folder:telegram`, `folder:petcube`, `folder:dine-out`). Ids are compared ignoring case.

**Folder kinds are written in lower case** since Oct 27, 2026, so folders that differ only by case (`Calls`, `calls`)
are one kind. Each is shown by a name (`query folderNames { id name }`, and `hiddenCollections.apps[].name`): an app the
rule knows as it spells it (`WhatsApp`, `Telegram`, `Signal`, `Facebook`, `Messenger`, `Snapchat`), else as most of
its files spell their folder, from what each sidecar says of where it was (`sentFrom`, `deviceFolder`, `importedFrom`,
`folders`; on a tie the spelling that sorts first, `Calls` before `calls`), else as the id has it. `folderNames` lists
every folder kind the files take or came from (a sound recording's folder too, below), hidden or marked.

**WhatsApp is a folder kind** since Oct 27, 2026, like every other app: `folder:whatsapp`. The old id `whatsapp`, and
a folder kind in any case (`folder:WhatsApp`, `folder:Calls`), is read in lower case wherever it is found, once, when
it is read: a sidecar's `source` when the store indexes it (its `sentFrom` keeping what was there when it had none, so
a later rewrite writes both), a phone's `startUpload` (`sentFrom` keeps what the phone sent), and `settings.json`'s
`hidden.sources`. The server's memory so holds one id for every file, relabelled or not, and any rewrite writes the
new one.

**One rule decides it**, `media.SourceOf`, on upload, on import and when sources are fixed. It reads the file's name,
where it was found (the import's `importedFrom`, or the uploading device's `deviceFolder`), its kind, its camera tags
and the user's marks, what the device sent (`sentFrom`, or `source` on a file placed before `sentFrom` was kept), a
sound recording's `source` now, the folder kinds the user's other files take and the sound folders the user marked
(`Store.FolderKinds`, below). A file Talk delivered is always `folder:talk` ([talk.md](talk.md)). For the rest, the first that matches:

1. A screenshot's name (`Screenshot_…`, with `screenshotApp` from it when it names an app) or a screen recording's
   (`Screen_Recording_…`, `Screen Recording …`): `screenshots`. The name wins over the folder, so a screenshot
   received in WhatsApp stays a screenshot and its app can still be hidden.
2. A WhatsApp name (`IMG-20230115-WA0012.jpg`, `VID-`, `AUD-`, `PTT-`, `STK-`, `DOC-`) or WhatsApp anywhere in the
   path: `folder:whatsapp`.
3. **A sound recording**: `folder:whatsapp` when the phone sent that (a voice message); `call` or `recording` when the
   user merged the folder it came from into calls or recordings ([Sound folders](#sound-folders)); `call` for a call
   (`facts.call`); otherwise **the source it has is kept** (`folder:calls`, `camera`, `other`…), never rewritten,
   only read in lower case. One merged by a mark the user took back goes back to what it had before: what the phone
   sent (a phone's own `call` or `recording` stays), or what it had when first relabelled (`sentFrom`), else the kind
   of its folder. A new one (no source yet) takes its folder as a photo does at 8 and 9: on import a folder becomes a
   kind only from 20 files, so a recorder's folder of a few files stays `other`.
4. A screenshot folder anywhere in the path: Screenshots, Screen recordings, and in Hebrew צילומי מסך (screenshots)
   and הקלטות מסך (screen recordings), with or without spaces, underscores or dashes: `screenshots`.
5. A messaging app's name or folder: Telegram (`photo_2023-01-15_12-34-56.jpg`, `video_…`), Signal (`signal-…`),
   Facebook (`FB_IMG_…`), Messenger (`received_…`), Snapchat (`Snapchat-…`): its folder kind.
   **On upload, a folder kind the phone gave**: its folder read as the Android app reads it (the folder inside
   `Pictures`, `Download`, `DCIM`… gives its kind; a file loose in one, or under `Android/`, has none; otherwise the
   top folder, an iPhone's album), else the folder kind it sent. The phone knows the app that saved the file, so its
   folder kind is overridden only by 1–5, never by camera tags or a camera's name (`Pictures/Petcube/20250928_211937.jpg`
   stays `folder:petcube`). A camera's folder (at 7) is never a folder kind: a phone that sent `folder:100ANDRO` gets
   `camera`.
6. Camera tags of a model the user marked not theirs: `received`.
7. A camera's folder anywhere in the path: `Camera`, a DCF folder (a number from 100 to 999 and five capitals,
   digits or underscores: `100CANON`, `101MSDCF`, Android's `100ANDRO` and `100MEDIA`), `SLOW_VIDEO`,
   `EDITED_VIDEO`, `Videocaptures`, or a burst's folder named as a camera names its files (`DSC_20190928033805229`);
   a DCIM folder right above the file (`DCIM/Flowers` is Flowers, at 8); a camera's name (`DSC_`, `DSCN`, `DSCF`,
   `DSC0…`, Samsung's `20250928_211937`, `IMG_20230115…`, `PXL_`, `VID_`, `MOV_`, `CAM`); or camera tags of any
   other model: `camera`.
8. On import, the folder right above the file, unless it is a shared folder (`Pictures`, `Download`…), a dated one
   (`2025-09`, `Photos from 2014`), the folder the import searched, or anywhere under Google Takeout: its year folders
   and albums are collections, kept in `folders`, not where a file came from. **And only when at least 20 of the
   user's files take it** (`media.MinImportedFolderFiles`), counted by the folder's name ignoring case: a folder of a
   few files (someone's name, `New folder`, an archive's leftovers) stays `other`, its name still in `folders`, or is
   `camera` when it is anywhere under a DCIM folder (`DCIM/Pitch` with 6 files).
9. Otherwise: on upload, what the device sent (it knows the app that saved a file loose in `Pictures/`, which the
   server can't), `other` when it sent none; on import, `other`. Images with no clue stay `other`.

So on upload the server overrides what the phone sent only on evidence of its own, and `sentFrom` keeps what was sent
either way.

**Folder kinds are counted once per run.** `Store.FolderKinds` runs the rule (without the minimum) over every file
of the data folder and counts, by name ignoring case, the files each folder an import found would give its kind, and
carries the user's sound-folder marks. Fixing sources counts once before the dry run or the real run decides
anything, so both decide by the same counts; an import counts the data folder's files and the run's new files once,
before it places any. The minimum is only for folders an import found: a folder kind a phone gave, and the apps the
rule knows, never need it. What a sound recording takes (3), the phone's folder kind before camera tags (5), the
minimum and the names are the server's alone; the Android app tells camera folders and Hebrew screenshot folders as
the server does (`SourceNames.kt` in journal-client-kmp).

### Cameras

Each photo's and video's camera is read when it arrives and kept as `facts.camera` (`{ "make", "model" }`), for
imported files too, and shown as `Media.camera`. `media.ReadCamera` is the one reader. It runs before the file's turn
(in `finish` for an upload, in `Import` after the copy is checked), never inside it:

- a photo's EXIF `Make` and `Model` are read by libvips inside the server (`vips_image_get_as_string` on an image
  opened for its header only; a few milliseconds), a DNG's from the file itself (`media.TiffExif`); only with
  `"vips_as_program": true` by `vipsheader -a` (about 350 ms to start on Windows). Without libvips the field is left out;
- a video's from its container's tags with ffprobe: Android's `com.android.manufacturer` and `com.android.model`,
  QuickTime's `com.apple.quicktime.make` and `.model`;
- the import passes the fields it already read with vipsheader and ffprobe.

`serverInfo.cameras` says whether the server reads them. Files placed before Oct 27, 2026 have none until
`scripts/read-cameras` reads them (see [Fixing sources](#fixing-sources)).

**The user's cameras.** The user marks which camera models were theirs, and the photos of a model marked "not mine"
are kept apart as sent to them (`received`, rule step 5). The marks are kept in `cameras.json` at the data folder's
root, beside `people.json` (not in `settings.json`, which `setHiddenCollections` writes whole), written in a turn by
the server only, and read by the import at its start:

```json
// cameras.json
{ "format": 1, "cameras": [{ "make": "Canon", "model": "Canon EOS 80D", "mine": false }] }
```

It holds only the user's own marks: a model nobody marked counts as theirs, so nothing moves until they mark one.
`query cameras` lists every model the library's files name, most files first, with its files, how many the import
placed, the years they were taken in, `mine`, `marked` and `pending`. `mutation setCamera(make, model, mine)` (make
and model compared ignoring case) writes the mark and answers at once: a model can have tens of thousands of files, a
turn each, and `/query` answers within two minutes. Its files then move in the background (`Store.Relabel`, one
rewrite each, keeping `sentFrom` and setting `correctedAt`, so each comes again in the change feed once): to
`received` when marked not mine, back to what the rule gives them when marked mine again. `pending` counts what is
left; a mark changed while a move runs is applied after it. A phone keeps its own label for its own files, so such a
photo still on the phone shows under Camera there.

### Sound folders

Sound recordings have two kinds of their own, `call` and `recording`, and the user chooses which folders sound
recordings came from are merged into which (Settings › Sound folders in the apps): a phone's `Call` and an import's
`Calls` into calls, `Voice Recorder` and `super_recorder` into recordings. A folder nobody marked keeps its own kind
(`folder:calls`), so nothing moves until the user marks one. The marks are kept in `sound-folders.json` at the data
folder's root, beside `cameras.json`, written in a turn by the server only, read by the import at its start and
copied by the [copies](copies.md):

```json
// sound-folders.json
{ "format": 1, "folders": [{ "id": "folder:calls", "as": "call" }, { "id": "folder:voice recorder", "as": "recording" }] }
```

**Which folder a sound recording came from** (`media.SoundFolderOf`) is read from what its sidecar says of where it
was, not from its `source`, so a file already merged into calls or recordings still counts under its folder: the
folder kind the phone sent (`sentFrom`), the phone's folder (`deviceFolder`, read as the Android app reads it), the
folder the import found it in (`importedFrom`, right above the file, unless a shared, dated or Takeout folder), the
first of `folders`, else the folder kind it has. Never WhatsApp's (a voice message stays one, whatever its folder) or
a camera's.

`query soundFolders { id name files imported as pending }` lists every folder sound recordings came from, most files
first (a marked folder with no files left too), named as most of its files spell it, with how many the import
placed, the mark (`CALL`, `RECORDING`, `NONE`) and `pending`. `mutation setSoundFolder(id, as)` (`id` the kind,
`folder:calls`, or the folder's name, `Calls`, ignoring case) writes the mark and answers at once, like
[setCamera](#cameras); the folder's recordings then move in the background (`Store.SetLabels`, a turn and a rewrite
each, keeping `sentFrom` and setting `correctedAt`, so each comes again in the change feed once) to what the rule now
gives them (step 3 of [Sources](#sources)): `call` or `recording`, or, with `NONE`, back to what they had before
(what the phone sent, else what they had when first relabelled, else their folder's kind). `pending` counts what is
left; a mark changed while a move runs is applied after it.

**Each move is journaled** as a relabel is ([Fixing sources](#fixing-sources)): `relabels/<UTC time>-sound-folders.tsv`
at the data folder's root, one line per file written and synced before its sidecar, so
`fix-sources --undo relabels/<…>-sound-folders.tsv` takes the move back. The undo puts back the sources only; the
mark stays in `sound-folders.json` until the user changes it, so a later relabel would merge the files again.

**Only sidecars change**: originals stay at `media/<year>/<year-month>/<name>`, placed by date only, and are never
renamed, moved or rewritten, by these moves, by camera marks or by fixing sources. `serverInfo.soundFolders` says the
server has them (and lower-case folder kinds and `folderNames`).

## Uploading a file

```
device                                                      server
──────                                                      ──────
sha256 of the file (on Android, of the unredacted original)
query missingMedia(hashes: [...])            ─────▶   which of these it doesn't have (≤ 1000 per call)
mutation startUpload(input: {sha256, size, …}) ───▶   UploadReady { url, offset, chunkSize }
                                                      | MediaExists (nothing to send)
                                                      | UploadRejected { reason }
PUT /upload/{sha256}                                  
    Content-Range: bytes 0-16777215/1987654321 ───▶   200 Upload-Offset: 16777216
PUT … bytes 16777216-33554431/1987654321      ───▶   200 Upload-Offset: 33554432
…                                                     
PUT … the last piece                          ───▶   checks the sha256, moves the file to
                                                      media/YYYY/YYYY-MM/, writes the sidecar
                                              ◀───   201 Upload-Offset: 1987654321
```

`PUT /upload/{sha256}` answers:

| Status | Meaning | What the device does |
|---|---|---|
| `200`, `Upload-Offset: n` | Piece stored, more expected | Send the piece starting at `n` |
| `201`, `Upload-Offset: size` | The file is stored. Also returned when a piece is repeated after that (a lost response). | Done |
| `400`, `Upload-Offset: n` | The piece ended early; what arrived is kept | Continue from `n` |
| `400` without `Upload-Offset` | Bad `Content-Range`, or `Content-Length` doesn't match it | Fix it (a client bug) |
| `404` | No upload started for this sha256, or it expired | `startUpload` again |
| `409` | The bytes don't have the declared sha256, or a JPEG XL doesn't make the JPEG its `encodedFrom` names ([JPEG XL](#jpeg-xl)); the upload is deleted | Hash the file again and start over (it may have been edited meanwhile); for a JPEG XL, send the JPEG itself |
| `413` | Piece larger than 64 MB | Send smaller pieces |
| `416`, `Upload-Offset: n` | The piece doesn't start where the received bytes end | Continue from `n` |

- **Resuming:** `HEAD /upload/{sha256}` returns `Upload-Offset` (and `Upload-Complete`). `startUpload`
  again also returns the offset. Either works after a dropped connection or a server restart. An upload whose
  every byte arrived but that was never filed (filing failed after the last piece, or the server stopped) is filed at
  the next `startUpload`, which then answers `MediaExists`; if filing fails again the upload starts over from 0
  (Nov 17, 2026: a device can't send a piece past the end, so it was asked for more forever).
- **Pieces:** the server asks for 16 MB (`chunkSize`) and accepts up to 64 MB. The bytes of a piece that breaks
  off are kept (they arrive in order, and the whole file is checked at the end), so the next piece starts where they
  ended; pieces needn't line up with anything.
- **Two devices, one file:** each sha256 is written by one request at a time, and the second device's
  `startUpload` reports `MediaExists` once the first has finished.
- **Expiry:** an unfinished upload is deleted 7 days after its last `startUpload` (checked hourly).
- **Rejections:** `UNKNOWN_ORIGINAL` / `UNKNOWN_PAIR` (upload that file first), `TOO_LARGE` (over
  32 GB), `NO_SPACE` (the upload would leave less than 1 GB free on the server's disk).

## Downloading and streaming

`GET /media/{sha256}` returns the original with its MIME type, `ETag: "<sha256>"`, and
`Cache-Control: private, max-age=31536000, immutable`, since the content of a sha256 never changes.
It supports `Range`, which is how videos and sound recordings stream and seek; neither is ever converted. A JPEG kept
as JPEG XL is `image/jxl` at its own sha256; asked for by the JPEG's sha256 it is that JPEG, made again byte for byte
([JPEG XL](#jpeg-xl)).

## Verifying before a device deletes its copy

`POST /media/{sha256}/verify` reads the original from disk again and hashes it, every time (nothing is remembered).
It answers `200 {"sha256": "…", "result": "ok" | "missing" | "mismatch"}`:

- `ok`: the original and its sidecar are there and the bytes have the sha256. Only then may a device delete its copy
  (the app's "Free up space" hashes its own copy at the same time; see the client's design.md). Asked by the sha256
  of a JPEG kept as JPEG XL, the JPEG is made again from the JPEG XL and hashed: `ok` only when it is the JPEG byte
  for byte (without libjxl, 503).
- `missing`: not in the index, or the original or its sidecar is gone from the folder (logged).
- `mismatch`: the original is there but its size or bytes are wrong. The server logs `THE ORIGINAL IS DAMAGED`;
  it doesn't repair it, and an upload of the same sha256 still answers `MediaExists`, so fix it by hand from the
  device's copy for now.

At most 2 files are hashed at once, so checks don't starve uploads of the disk. There is no time limit (a 32 GB
video on a slow disk takes minutes); hashing stops when the device drops the request.

## Previews

`GET /media/{sha256}/preview?w=1080&h=1440&fit=cover&crop=0.1,0.2,0.5,0.5&fmt=webp&q=high`

| Parameter | Meaning |
|---|---|
| `w`, `h` | The **physical pixels** the client will draw, 1–4096. The answer has exactly this size, so it is drawn 1:1 with no scaling on the device. |
| `fit` | `cover` (default): fills the box, centered, cutting off what doesn't fit. `contain`: fits inside the box, so one side may be shorter. |
| `crop` | Optional `x,y,w,h` as fractions of the **upright** photo (rounded to 1/10000): a story tile's focus and zoom. It is cut from the full-resolution original, so a 4× zoom stays sharp. |
| `fmt` | `webp` (default), `jpeg`, `heif` (HEVC, 4:2:0 so phones decode it), `avif` (AV1, 4:2:0) or `jxl` (JPEG XL). |
| `q` | `low`, `medium`, `high` (default) or `max`: libvips Q 50, 70, 85, 95. |

- Made with libvips in one scaling step from the original (`thumbnail`, then `extract_area` when
  something is cut off). EXIF orientation is applied, and the colour profile (Display P3) is kept;
  other metadata is dropped. Quality 90.
- **libvips runs inside the server** (`media/vipslib*.go`, since Oct 23, 2026). It is loaded once at start, the
  same library `vips.exe` runs (`libvips-42.dll` in `vips/bin`, Homebrew's `libvips.42.dylib`, or Linux's
  `libvips.so.42`), and called through purego like ONNX Runtime, with no cgo.
  - **Why:** starting `vips.exe` and `vipsheader.exe` cost about 350 ms each on Windows before any work. On 20 of
    the owner's photos, a grid preview went from 365 to 219 ms (JPEG) and 827 to 673 ms (HEIC).
  - **Only fixed-argument calls are used:** an operation is made by name, its properties set one by one, then
    built, because variadic C calls break on Apple Silicon.
  - **On Windows the server searches `vips/bin` for DLLs first**, so libvips's HEIF and JPEG XL modules (loaded
    later) never pick up another libvips on the PATH, such as the official build, whose libheif has no HEVC.
  - **The programs stay as the fallback:** when the library can't be loaded, and for a file it failed on (until a
    restart).
  - **The risk:** a crash in libvips now takes the server down. `"vips_as_program": true` in config.json keeps
    libvips out of the server, and `"libvips"` names the library's path.
- **DNG (RAW)** previews show the raw data, never the JPEG a DNG carries. Most DNGs are read by libvips
  (LibRaw). Samsung's Expert RAW and Pro mode DNGs (DNG 1.7: demosaiced "linear" data compressed with JPEG XL,
  which LibRaw can't unpack) are developed by the server (`media/develop.go`): libvips decodes the JPEG XL, then
  the DNG's own colour processing is applied (black and white levels, white balance and its ColorMatrix /
  ForwardMatrix to sRGB, BaselineExposure, the ProfileGainTableMap that lifts the shadows, a soft roll-off of
  highlights, its default crop and orientation). Inside the server this happens in memory: each JPEG XL tile is
  decoded from the DNG's own bytes, the tiles are joined, and the developed pixels go straight into the preview,
  with no temporary files. The result is kept full size as `developed.jpg` beside the photo's previews when the
  user's `preview_cache` is on (about 2.5 s for a 24 MP photo, so with the cache off every preview of such a DNG
  takes that long).
  libvips needs JPEG XL support for this: Homebrew's has it, and so does the Windows bundle.
- **Never scaled up.** When the box is bigger than the photo, the preview keeps the box's shape at the
  photo's own resolution (so it's smaller than asked); the client scales it on screen.
- Served with `Cache-Control: immutable`; devices keep each size they ask for, and ask for a size only when they
  have neither it nor the original. **Kept on the server only with `"preview_cache": true`** in the user's entry in
  `config.json` (off by default): then under `.cache/previews/`, and when they pass `preview_cache_max_gb` (default
  50) the least recently used are deleted (checked hourly). Without it each preview is made in a temporary folder,
  sent and deleted.
- **Videos** get their poster: the first keyframe at 1 s or later (halfway through a shorter video), taken by
  **ffmpeg** with the video's rotation applied, HDR (HLG or PQ) tone-mapped to standard range, then made into the
  preview like a photo.
  - **Why a keyframe:** ffmpeg decodes only keyframes, instead of every frame from the keyframe before 1 s.
    The owner's phone puts a keyframe every 1.1 to 1.6 s, and a 4K HDR poster went from about 3.7–4.4 s to 1.3–1.7 s
    (Oct 23, 2026).
  - **Why 1 s in:** the very first frame, though always a keyframe, is often black or blurry while the camera
    settles.
  - **When there's no keyframe there** (a short video), the first frame is taken.
  ffmpeg is found like libvips (`"ffmpeg"` in config.json, the PATH, or Homebrew; on Windows `winget install
  Gyan.FFmpeg`). The frame is kept as `poster.jpg` only with `preview_cache` (about 2 s for a large video on a disk).
- **The very first frame**, when a phone asks for it (`&frame=first`; the owner's choice, Nov 8, 2026: a poster
  should be what the video starts with): ffmpeg decodes from the start and takes the first frame shown, as a player
  would (its edit list and frame order applied), even where that isn't a keyframe. Only the first group of frames is
  read. Kept apart, as `first-frame.jpg`, with `preview_cache`; any format a preview can have (`fmt=jxl` too).
- **`GET /media/{sha256}/frame`**: the first frame as a video of its own, for a phone that decodes video
  thumbnails itself (a setting, off by default). ffmpeg copies the first frame's compressed data into a one-frame
  MP4 with the video's rotation and colour tags, decoding and encoding nothing, so the server does almost no work.
  It is the least a phone can decode the frame from: about one keyframe, 0.3 to 2 MB for a phone's 4K video, against
  tens of kilobytes for a preview. A phone's recordings start with a keyframe; a video whose first shown frame
  isn't one (an open group of frames) gets its first keyframe. `404` for what isn't a video, `503` without ffmpeg.
- Answers: `422` bad parameters, `404` unknown sha256, `503` when libvips (or, for a video, ffmpeg) isn't installed (the server logs this at startup; set `"vips"` in config.json if it's
  installed somewhere unusual).

`query media(sha256)` returns the facts, plus `versions` (edits of this photo) and `paired` (files
that name it in `pairedWith`).

`query storageUsage` returns how many photos, videos and sound recordings (`audio`) the user has and the bytes
their originals take (`photoBytes`, `videoBytes`, `audioBytes`, `bytes`), counted from the index, so it answers at once. Sidecars, uploads in
progress and previews aren't counted. The app shows it in Settings → Backup.

All of these need a client certificate, like everything except enrollment
(see [authentication.md](authentication.md)).

## Change feed

`query changes(since: String, limit: Int = 2000, kinds: [MediaKind!])` returns pages of `Change { kind: MEDIA,
path: "media/<sha256>", deleted, hidden, media }`, oldest change first, with a `cursor`, `hasMore`, and `remaining` (how many
changes come after the page, for a progress count). A new device starts without `since` and calls again with each
page's cursor until `hasMore` is false; afterwards it asks with its saved cursor for what changed since (an empty page
returns the same cursor). With `kinds`, only files of those kinds come (Audio Logs asks for `[AUDIO]` and never pages through the photos); the cursor moves past the rest all the same, so a device asks with the same kinds each time. A file changes when it is uploaded, and again when a scan writes its answer into the sidecar
(see [Nudity scan](#nudity-scan)), its source is corrected (see [Fixing sources](#fixing-sources)) or it is marked
private or unmarked (see [Private files](#private-files)), tucked away or brought back (see
[Tucked away](#tucked-away)), or its note is written or deleted (see [Notes](#notes)): it then comes again, whole,
note and all. To a device the server keeps
from private files, a private file comes as `deleted`, and so does a file the user hides (one of the
[hidden collections](#hidden-collections), or nudity) to every device, with `hidden` set, so the device leaves out its
own copy too. A JPEG kept as JPEG XL comes as `deleted` (its JPEG's sha256) right before its JPEG XL, whose
`encodedFrom` names the JPEG, and as `hidden` too when the user hides it, so the device leaves out its own copy of the
JPEG ([JPEG XL](#jpeg-xl)). Pages are at most 5000; responses to `/query` are gzipped
when the client accepts it.

- **The cursor** is opaque. It carries where the device is in the feed (the time of the last change and sha256 of
  the last original in the page) and the view it was given out for: whether private files were withheld, and what
  was hidden. A cursor is never wrong to send:
  one the server can't read (a format from another server, or damaged) starts the feed again from the beginning,
  with hidden files as `deleted`, since what the device holds is unknown.
- **Cursors are signed** (Nov 19, 2026): the server adds an HMAC with a key it keeps in `.cache/feed.key` (made at
  the first start; `Store.SignCursors`). A device kept from private files that sends a cursor without a good
  signature starts the feed again from the beginning, so it can't send a cursor it wrote itself to have private
  files sent as changes it "already has" (and so learn their sha256). Other devices take unsigned cursors as before,
  so apps saved before the change go on.
- **When the view changes** (the device's private setting, or the user's hidden collections), the next sync gets
  only the files whose visibility changed: the ones now hidden as `deleted`, the ones shown again whole, in pages
  (`remaining` counts them), and then the feed goes on where it was. Everything else stays as the device has it. If
  the view changes again before that change-over is read to the end, the feed starts again from the beginning.

## Nudity scan

The server scores every photo and video for nudity with [NudeNet](https://github.com/notAI-tech/NudeNet)'s
detector (`320n.onnx`, a small YOLOv8 model, AGPL-3.0) on ONNX Runtime, the same runtime as search and faces, with
no Python (package `nudity`). `go run ./scripts/bundle-onnx` downloads it to `models/nudenet/320n.onnx`
(`nudity_model` in config.json); without it nothing is scanned, the server says so at start, and
`serverInfo.nudityScan` is false. It writes the answer into the sidecar:

```json
"detected": {
  "nudity": { "score": 0.93, "model": "nudenet-320n", "scannedAt": "2026-10-20T19:24:10Z" }
}
```

- The score is NudeNet's highest confidence in an exposed breast, genitals, buttocks or anus; 0 when it finds none.
- It is never a tag: the user's tags stay theirs. The API gives it as `Media.nudity` (null until scanned).
- **The server hides what scores high** on every device, like a hidden collection (see
  [Hidden collections](#hidden-collections)): from 0.5 until the user chooses another score or turns it off. A file
  not scanned yet isn't hidden, so a new file shows until the scan has read it.
- **It runs by itself**, the first index of the server's reader ([indexes.md](indexes.md)): the files not scanned
  yet, newest upload first, then each upload as soon as it finishes and imports within 30 seconds. A file that can't
  be scanned is tried again after the server restarts, and listed in `.cache/nudity/nudenet-320n.failed.log` (when,
  sha256, path, why).
- It reads the photo fitted in 320×320, made from the original (a video's poster frame), and does what NudeNet's own
  `detect` does: pads it with black to a square at the right or bottom (320×320, so NudeNet's own resize changes
  nothing), gives it as blue, green and red planes of 0 to 1 (NudeNet's order), keeps each box whose
  surest label reaches 0.2, and of boxes that overlap by more than 0.45, whatever their labels, the surest over 0.25.
- `go run ./scripts/scan-nudity --user hen` scans a data folder without the server (or beside it: see "Several
  processes on one data folder"), and prints what scores 0.5 or more. Files already scanned by the same `model` are
  skipped, so a stopped run continues where it stopped; `--rescan` scans everything again.

## Private files

The user can mark files private from the apps: `mutation setPrivate(sha256s: [Sha256!]!, private: Boolean!)`, at
most 1000 per call. It returns the files that changed. The mark goes in the sidecar, beside the facts:

```json
"privacy": { "private": true, "setAt": "2026-10-21T12:19:09Z", "setBy": "Pixel 9 Pro" }
```

- It is the user's choice, so it is never in `detected` (model output). Unmarking keeps the field with
  `"private": false` and a new `setAt`, so the change comes again in the change feed like any other.
- A file is marked with everything that goes with it, through `versionOf` and `pairedWith` either way: the photo and
  its edits, a Live Photo's video, a RAW and its JPEG. An edit or paired file uploaded later of a private file is
  private from the start (`setBy` is the device that uploaded it).
- The API gives it as `Media.private`. **Clients hide private files themselves**: not shown while "Show private
  media" is off (the default), and nothing of them is fetched. `searchMedia`, `people` and `similarFaces` leave them
  out unless asked to include them (`includePrivate`).

**Keeping private files from a device.** By default every device gets private files, flagged. A device can be kept
from them entirely, for example a tablet others use: `journal-server private <serial> withhold` (`allow` undoes it;
`journal-server devices` shows which are withheld). This is `withhold_private` in `devices.json`. Such a device:

- doesn't get private files in its change feed. A file marked private after the device had it comes as `deleted`, so
  the app drops it. Changing the setting makes the device's next sync take back, or get again, exactly the private
  files it already had (its cursor says which way it was given; see [Change feed](#change-feed)).
- gets `null` from `media(sha256:)`, and `404` from `/media/{sha256}` and its `/preview`, as if the server didn't
  have the file. Edits and paired files it can't see are left out of `versions`, `paired`, `versionOf` and
  `pairedWith`.
- may mark files private but not unmark them (it can't see them).
- still learns that the server has a private file it holds itself: `missingMedia` doesn't list it, `startUpload`
  answers `MediaExists`, and `/verify` checks it, so it isn't uploaded again and its own copy can be freed. It learns
  nothing it didn't have. Its own copies of private files on the phone are not hidden by the server.
- Certificates made outside enrollment are not in `devices.json` and always get private files.

Withholding protects what a lost device holds better than the apps' hiding, since nothing private reaches it. Revoke a
lost device in any case (see [authentication.md](authentication.md)).

## Tucked away

A lighter hiding than private, asked for by the owner on Nov 8, 2026: the user tucks files away from the apps'
feeds without making them private. `mutation setTucked(sha256s: [Sha256!]!, tucked: Boolean!)`, at most 1000 per
call, returns the files that changed (`serverInfo.tuckedAway` says the server has it). The mark sits in the sidecar
beside `privacy`:

```json
"tucked": { "tucked": true, "setAt": "2026-11-08T19:02:11Z", "setBy": "Pixel 9 Pro" }
```

- As with private, it is the user's choice (never in `detected`), bringing a file back keeps the field with
  `"tucked": false` and a new `setAt` so the change comes in the change feed, and a file is tucked with everything
  that goes with it (`versionOf`, `pairedWith`); an edit or paired file uploaded later of a tucked file is tucked from
  the start. Private and tucked are separate marks; a file may have both.
- The API gives it as `Media.tucked`. **Search never finds a tucked file**: `searchMedia`, `similarMedia`,
  `duplicates`, `people` and `similarFaces` leave it out, even with `includePrivate`. It still counts as read in their
  `indexed` and `total`.
- **Everything else treats it as any file.** It is not part of a device's view: every device gets it in the change
  feed (flagged), with `/media`, its preview and the copies, also a device kept from private files. The apps hide it
  from their feeds until the user reveals it (behind the phone's lock), and leave it out of the search they do on the
  phone (from the flag in the feed), so the [local indexes](search.md) keep it.

## Notes

What the user writes about a photo and how they arrange it in the apps, asked to be synced by the owner on Nov 8,
2026: its title and paragraph with their earlier versions, tags, crops, Moments sets and the photo a set opens on,
whether it is on the storyline, where the viewer was zoomed. The apps own these fields (journal-client-kmp
docs/design.md "Notes"); the server keeps the note as a JSON object, as sent, without reading it, so a newer app's
fields are never lost. It sits in the sidecar:

```json
"note": {
  "content": { "v": 1, "title": "Beach day", "text": "…", "tags": ["Sea"], "updatedAt": "2026-11-08T19:02:11Z" },
  "setAt": "2026-11-08T19:02:12Z",
  "setBy": "Pixel 9 Pro"
}
```

- `mutation setNote(sha256, note: String, baseVersion: String): SetNoteResult` replaces it (`serverInfo.notes` says
  the server has it). `note` is the JSON object as text, at most 256 KB once compacted; null or `{}` deletes it, which
  keeps the field without `content` and with a new `setAt`, so the change comes in the change feed. A note that isn't a
  JSON object, or is too large, is refused with `INVALID_ARGUMENT`.
- **Versions, not locks.** A note's version is the sha256 of its content as kept (compacted), in hex
  (`Media.noteVersion`). The device sends the version it changed as `baseVersion` (null when it had none). When the
  file's note is still that one, it is replaced and the answer is `NoteSaved`; when another device changed it since,
  nothing is written and the answer is `NoteConflict` with the note as it is now: the device merges its change into it
  (the apps keep both writings, one as an earlier version) and sends again with that version. Sending the note the
  file already has changes nothing.
- The API gives it as `Media.note` (the object as text) and `Media.noteVersion`, in the change feed with the rest of
  the file. A note is per file: an edit or paired file has its own. A JPEG kept as JPEG XL keeps its note (the sidecar
  is carried over), and `setNote` finds it by either sha256.
- **Hidden with its file.** A file a device may not see (hidden, or private on a device kept from private files) comes
  as `deleted`, note and all, and its note can't be written from that device. A tucked file's note is sent like the
  file; the apps keep a tucked photo's writing out of their feeds and search with the photo. The server's search never
  reads notes.
- Notes go to the [copies](copies.md) with the sidecars. A sidecar whose `note` is in another shape (written by hand
  or by a tool) is read as no note and written back as it was; fields the server doesn't know are kept too.
- **Each app has its own note** (owner's call, Nov 16, 2026; `serverInfo.appNotes`). `note` is journal's (and every
  device's enrolled before apps); any other app's is in `appNotes` under its name, e.g. `"appNotes": {"audio-logs":
  {"content": {…}, "setAt": …, "setBy": …}}`. `Media.note`, `Media.noteVersion` and `setNote` are always the asking
  device's app's own (`auth.AppFromContext`, `Sidecar.NoteOf`, `Store.SetAppNote`), so no app sees or replaces
  another's; the file comes again in every device's feed when any of them changes.

## App data

What an app keeps on the server for the user apart from any file: Audio Logs' labels (names, colors), journal's tags.
Owner's request, Nov 16, 2026: each app's own, so one app's labels never show in another. Kept in the data folder as
`apps/<app>/<name>.json` (`{"v": 1, "content": {…}, "setAt": …, "setBy": …}`, `media/appdata.go`), written in a turn,
and copied with the [copies](copies.md) (`apps/` beside `relabels/`).

- `appData(name)` is the asking app's data called `name` (1–40 lower-case letters, digits or dashes): `content` (a
  JSON object as text) and `version` (its sha256), null when there is none.
- `setAppData(name, content, baseVersion)` replaces it, at most 1 MB, null deleting it, as `setNote` does: when
  `baseVersion` is no longer the data's version, nothing is written and `AppDataConflict` brings it as it is now.

## Hidden collections

The user can hide whole groups of files on every device, without deleting them (Settings → Private media → Hidden
collections in the apps): all the files of any app or folder they came from (a folder kind: WhatsApp, Telegram,
Petcube; `hiddenCollections.apps`), the screenshots of chosen apps (by `facts.screenshotApp`, compared ignoring case),
screenshots whose name says no app, the files sent to the user (source `received`, "Sent to you": photos from a
camera they marked not theirs; see [Cameras](#cameras)), the files the [nudity scan](#nudity-scan) scored at a chosen
score or more, and [sound recordings](#sound-recordings): recordings, calls and voice messages, each hidden until the
user shows it. One exception: a device enrolled by Audio Logs (`app` `audio-logs`, docs/authentication.md) has its
own choice of sound recordings instead (`Store.ViewFor`'s `audio`, from `auth.ViewFor`): recordings always, since it
uploads them and plays them back, and calls and voice messages only once the user turns them on in that app
(`setSoundRecordingsShown(calls:, voiceMessages:)`, read with `query soundRecordingsShown`; kept per device in
`devices.json` as `show_calls` and `show_voice_messages`, off by default, carried over a renewal). Changing it restarts
that device's feed, which then sends the calls or voice messages as added or deleted. Audio Logs never gets the user's
private files either (`Device.WithholdsPrivate`; owner's call, Nov 16, 2026): a recording marked private leaves it on
every phone. The rest of what the user hides stays hidden from it too.
`query hiddenCollections` lists them with how many files each has, hidden or not, and how many of those the import
placed (`imported`, files whose `uploadedBy` is `import`; the rest came from devices, so apps can say what is hidden of
each), apps with most files first (a
hidden app with no files left is listed too, so it can be shown again), and for nudity how many files score that
much and how many aren't scanned yet. `mutation setHiddenCollections(input:)` replaces the whole choice (its
`nudity` and `audio` may be left out to keep them) and answers the same list. The choice is the user's, not a device's, and is
kept at the data folder's root, so it moves with the data:

```json
// settings.json
{ "format": 1, "hidden": { "sources": ["folder:whatsapp", "folder:telegram"], "screenshotApps": ["Bumble", "OkCupid"], "screenshotsWithoutApp": true, "nudityFrom": 0.5,
             "audio": { "recordings": true, "calls": false, "voiceMessages": true } } }
```

`sources` holds kinds, compared ignoring case and written in lower case; an old `whatsapp` or `folder:WhatsApp` there
is read as `folder:whatsapp` (the view's key is the same, so no feed restarts for the case). In GraphQL,
`hiddenCollections.apps` lists every folder kind by its name (`WhatsApp`, `Telegram`, `Petcube`; see
[Sources](#sources)) with its files and imported counts, most files first, and `setHiddenCollections` takes
`apps: [String!]` (names, or kinds like `folder:telegram`). A server from before Oct 27, 2026 compared sources
exactly and hid no folder kind but WhatsApp: hiding any other app is new, so going back to one loses only that. `whatsapp` stays for apps from before `apps`: it is answered as the WhatsApp entry, and in the
input it is optional and, when sent, hides or shows WhatsApp beside `apps` (left out, `apps` keep what is hidden
now). `Hidden.Key` hashes the normalized ids, so the first read of an old `settings.json` restarts every device's
feed once.

Sent to you is hidden by `received` in `sources`. It is not a folder kind, so `apps` doesn't list it and sending
`apps` leaves it as it is: `hiddenCollections.sentToYou` (named "Sent to you") counts its files, and
`setHiddenCollections` takes `sentToYou: Boolean` to hide or show it (left out, it stays as it is).

`nudityFrom` is the score from which files are hidden, `0` for none. A data folder without settings.json, or one
written before the server hid nudity (no `nudityFrom`), hides from 0.5, as the apps used to do themselves. Likewise
without `audio` every sound recording is hidden.

- **The server does the hiding**, as for a device kept from private files: a hidden file comes in the change feed as
  `deleted` and `hidden` (also in a feed from the start, for the phone's own copy; see below), `media(sha256:)` is `null`, `/media/{sha256}` and
  its preview answer 404, `storageUsage` doesn't count it, and `searchMedia`, `people` and `similarFaces` don't find
  or count it. An edit or paired file of a hidden file is hidden with it. The apps drop it like a deleted one, with
  their cached previews and originals of it.
- **Nothing is deleted or rewritten**: originals and sidecars stay as they are. Showing a collection again brings
  its files back.
- A file the scan scores later comes again in the feed (its sidecar changed), as hidden if it scored that much.
- Changing the choice makes every device's next sync drop the files now hidden and get back those shown again, and
  nothing else (the cursor carries what was hidden when it was given out; see [Change feed](#change-feed)).
- `missingMedia`, `startUpload`, uploads and `/verify` still see hidden files, so a phone never uploads one again
  and can still free its own copy. For a file hidden from the device, `startUpload`'s `MediaExists` carries only
  what the device sent (its sha256, name, kind and size), never the file's note, facts or name on the server.
  `text`, `faces`, `aesthetic`, `moveFace`, `markFaces` and `nameFace` answer as if a hidden file weren't there. The server can't reach the phone's own copies in its gallery: `hidden` tells the
  app to leave out its copy with that sha256 too (once backup has read it).

## Sound recordings

Recordings of events, recorded phone calls and WhatsApp voice messages are files of `kind` `audio` (GraphQL
`AUDIO`), brought in by [the import](#importing-files-already-on-the-servers-disk) or uploaded by a phone backing up
folders the user picked (see "Uploaded" below). They sit in the month folder of
when they started, like any file. Each is in one of three [hidden collections](#hidden-collections), all hidden on
every device until the user shows them (`media.AudioCollectionOf`), told first by its kind (`call`, `recording`,
`folder:whatsapp`; see [Sound folders](#sound-folders)), then as below:

- **calls**: a sidecar with `call`, who the call was with, as the recorder named the file. Samsung names a call
  after the contact or, without one, the number, so usually only one is known:

  ```json
  "call": { "contact": "אבא" }      // or { "number": "0501234567" }, or {} (Memento's Audio/Calls)
  ```

  `mutation setCall(sha256:, call: {contact, number})` corrects it (both are replaced; empty is none), and makes
  a recording set so a call. It sets `correctedAt`, so the file comes again in the change feed. `call` is the
  device's to show, never a model's.
- **voiceMessages**: `source` `folder:whatsapp` (`PTT-20250208-WA0004.opus`, `AUD-…`).
- **recordings**: `source` `recording`, and any other.

`takenAt` is when it started and `durationMs` its length; GraphQL's `Media.endedAt` is the two added up, so an app
can show where a recording starts and ends and the photos taken in between. A WAV is kept as FLAC (the same sound in
about half the bytes); its sidecar's `encodedFrom` names the WAV, which isn't kept:

```json
"encodedFrom": { "sha256": "4be1…09", "mimeType": "audio/wav", "size": 51732524 }
```

**A WAV is never kept**: wherever it comes from (the import, a phone that encoded it, or an upload of the WAV itself,
which the server encodes with ffmpeg at its highest effort that stays within the FLAC subset: level 12,
prediction order 12, exact Rice parameters), there is only the FLAC, with both sha256s. Everything a device asks by sha256
answers a WAV's as its FLAC (`Store.Find`, with an index of `encodedFrom`): `missingMedia` doesn't list it,
`startUpload` answers `MediaExists`, `media(sha256:)` is the FLAC, and `/verify` re-hashes the FLAC against its own
sha256. So neither the WAV nor the FLAC is sent again, and a phone freeing space can verify whichever it holds.
Importing that WAV again finds the FLAC too (`Store.EncodedFrom`). A sound recording has no picture:
`/media/{sha256}/preview` answers 404, and no index reads it (nudity, faces, text search, OCR, similar photos and
aesthetic scores all list the kinds they read). It plays from `/media/{sha256}` with `Range`, as a video does.
`serverInfo.audio` says the server knows sound recordings.

**Uploaded** (Oct 25, 2026): a phone uploads sound recordings like photos, with `kind: AUDIO` and two optional
fields of `StartUploadInput`:
- `call: {contact, number}`, for a file from a folder of calls; `{}` is a call with no one named.
- `encodedFrom: {sha256, mimeType, size}`, for a FLAC the phone made from a WAV. When that FLAC is stored already
  without it, `startUpload` answers `MediaExists` and records the WAV on it, so the WAV is found from then on.

Before placing the file (outside the turn, as it is slow), the server reads it with ffprobe (`media.ProbeAudio`,
shared with the import in `media/audionames.go`):
- its length and the format inside;
- when it started, from the name or ffprobe's creation time less the length, with names read in the zone of the
  phone's `takenAt`;
- who a call was with, from Samsung's names.

`AUD-`/`PTT-` names get `source` `folder:whatsapp` (the rule's step 2). When ffprobe can't read the file, the phone's facts stay. An uploaded WAV
is encoded to FLAC first (`Store.keepAsFLAC`). Without ffmpeg its last piece answers 503 and the upload is kept for a
later try; `serverInfo.encodesWav` says whether it can.

### Pages of recordings

`recordingsPage(before, after, limit)` (`serverInfo.recordingsPage`, `Store.RecordingsPage`) lists the sound
recordings the device sees a page at a time, newest first by when each was made (`takenAt`, else when it was
uploaded), for an app that lists them without reading the whole change feed (Audio Logs, whose feed would carry every
photo too). Without a cursor it is the newest `limit` (1–500, 50 by default); `before: <older>` the next older ones;
`after: <newer>` the ones just newer, still newest first. A cursor names a place in that order, not a file, so a
recording deleted since doesn't break paging.

## JPEG XL

JPEG photos are kept as JPEG XL (the owner's choice, Oct 28, 2026), losslessly: libjxl packs the JPEG's own
compressed data again with JPEG XL's better coding, and keeps everything else the JPEG had (its markers, Exif, the
order of its bytes) in a `jbrd` box, so **the very same JPEG, byte for byte, can be made again from it**. That is
checked every time before a JPEG is replaced (`JXL.Keep` packs it and makes the JPEG again; only an identical JPEG
lets the JPEG XL in). Phone photos come out about 20% smaller; the pixels are the JPEG's (libjxl moves Exif's
orientation into the JPEG XL's header, so it is decoded upright, as the JPEG was).

The JPEG XL is the file from then on, under **its own sha256**, beside where the JPEG was and named like it
(`IMG_1234.jpg` → `IMG_1234.jxl`), `mimeType` `image/jxl`, with the JPEG in `encodedFrom`, as a WAV kept as FLAC has:

```json
"encodedFrom": { "sha256": "9f2c…e1", "mimeType": "image/jpeg", "size": 3456789, "fileName": "IMG_1234.jpg" }
```

- **The JPEG's sha256 still finds it**, as a WAV's finds its FLAC (`Store.Find`): `missingMedia` doesn't list it,
  `startUpload` answers `MediaExists`, `media(sha256:)` is the JPEG XL, `setPrivate` and `similarMedia` take it for the
  JPEG XL (a phone names its gallery copy by the JPEG's), an import of the JPEG finds it, and
  `/verify` makes the JPEG again and hashes it, so a phone holding the JPEG may free its space. `GET /media/{the
  JPEG's sha256}` gives the JPEG back (made again, `image/jpeg`); `GET /media/{the JPEG XL's}` the JPEG XL. Comparing
  for duplicates, the JPEG's sha256 is in the sidecar.
- **The sidecar is the JPEG's** (facts, privacy, the nudity scan, the note), with the JPEG XL's sha256, size, type
  and name, and `correctedAt` set to the time it was kept, so it comes in the change feed: there the JPEG comes as
  `deleted` right before its JPEG XL. Edits and paired files that named the JPEG (`versionOf`, `pairedWith`) are
  rewritten to name the JPEG XL (and come again too). The people the user named in face search keep naming the JPEG
  in `people.json`, which only the server writes; face search finds them by the JPEG XL (`people.current`).
- **The indexes aren't read again**: the pictures are the same, so each index (faces, OCR, search, similar photos,
  aesthetic scores) gives the JPEG XL the JPEG's results (`reading.Carrier`), and the nudity score came with the
  sidecar. The JPEG's records stay in the caches unused; results are shown only for files in the store.
- **Previews** are made from the JPEG XL by libvips (it reads JPEG XL, which the Windows bundle has).
- **When**: an uploaded JPEG photo is kept so before it is placed (`Store.keepUploadAsJXL`, its camera read from the
  JPEG first). A phone may send the JPEG XL itself, with the JPEG in `StartUploadInput.encodedFrom` (and its
  `fileName`); the server makes the JPEG again before placing it and answers `409` (`ErrNotTheJPEG`) unless it is
  byte for byte the JPEG named. The files already there are kept so by `journal-server jxl` (below).
- **What stays a JPEG**: a JPEG libjxl can't keep (CMYK, arithmetic coding, some unusual encoders, a damaged file),
  one whose JPEG XL wouldn't be smaller, and every JPEG while libjxl isn't loaded. libjxl is found beside the vips
  program (`vips/bin/libjxl.dll` from `scripts/bundle-vips`, Homebrew's `lib/libjxl.dylib`), or at `"libjxl"` in
  config.json, and loaded through purego like libvips; `serverInfo.keepsJpegAsJxl` says whether it is.
- **On disk**, `Store.KeepAsJXL` packs and checks before its turn; in the turn it places the JPEG XL and its sidecar,
  then deletes the JPEG's sidecar and the JPEG, all recorded first in `.cache/jxl/replacing/<the JPEG's sha256>.json`
  and the record deleted once done. A process killed in between (Ctrl+C never is: it stops between files) leaves the
  record, and the next process to open the folder (the server, a script) settles it in a turn: with the JPEG XL's
  sidecar written, it finishes (the JPEG XL checked whole by its sha256, then the JPEG's sidecar and the JPEG, checked
  to be that JPEG, deleted); without it, it undoes (the JPEG XL it placed deleted; the JPEG was never touched). The
  temp files of a stopped write go too, so no spare copy is left. A JPEG XL that isn't whole is never trusted: the
  JPEG and the record stay, and the log says so. Until then the index leaves a JPEG left beside its JPEG XL out (its
  sha256 is a JPEG XL's `encodedFrom`), and other processes on the folder drop the JPEG when they catch up
  (`indexItem`). The [copies](copies.md) drop the JPEG too, once the copy's JPEG XL is checked to make it
  byte for byte: only the JPEG XL is kept anywhere.

**The files already there** (`journal-server jxl`), made to run overnight beside the server:

```bash
go run . jxl --user hen --dry-run              # packs 200 JPEGs in memory: what a run would save, and how long
go run . jxl --user hen --until 07:00          # keeps them as JPEG XL until 07:00; run again to continue
go run . jxl --user hen --report               # what has been saved so far, from the sidecars
```

It packs `--jobs` files at once (half the CPUs), one turn each to place them, oldest month first, and says every 10
seconds how far it is: the percent done, the JPEGs' size so far and their JPEG XLs', how much smaller, the rate and
the time left. `--limit n` stops after n files, Ctrl+C after the files in hand; killed outright, the next run (or the
server's next start) finishes or undoes the file it was placing. It ends, as `--report` does, with what keeping JPEGs as JPEG XL has
saved: the JPEGs kept and their JPEG XLs, in bytes and percent, the JPEGs still JPEG, and the whole data folder's
originals before and after. JPEGs it couldn't keep are listed in `.cache/jxl/failed.tsv` with why, and skipped by
later runs (`--retry` tries them again). With `"index": "daily"`, a JPEG XL gets its JPEG's index results at the next
`journal-server index` run; until then text search, faces and the others don't find it.

## Search

Files can be found by a description in words with `searchMedia(text: "dog on the beach")`. It runs a SigLIP 2 model
with ONNX Runtime inside the server, no Python. See [search.md](search.md).

## Faces

Files can be found by the people in them: the server finds the faces in each file, puts alike faces in groups, and
the user names a group once (`people`, `namePerson`, `searchMedia(people: […])`, `similarFaces`). Two small open
models, YuNet and SFace, run on the same ONNX Runtime. See [faces.md](faces.md).

## Fixing sources

Files placed before the rule was what it is now (see [Sources](#sources)) keep the source they were given then:
imports labelled camera photos `other` when they weren't under `DCIM`, and WhatsApp was `whatsapp`. Two scripts
bring them in step, per user (each user in config.json), in this order, each first with `--dry-run`. Both may run
beside the server and imports: they take turns at writing (see
[Several processes on one data folder](#several-processes-on-one-data-folder)).

**`go run ./scripts/read-cameras --user hen [--dry-run]`** reads each original's camera tags (`media.ReadCamera`,
as an upload does: libvips inside the script, `vipsheader` only with `"vips_as_program": true`, which takes about a
third of a second a file, ffprobe for videos) and writes only `facts.camera`, one turn per file, leaving the rest of
the sidecar as it is on disk and `correctedAt` as it was (a file's camera is read when its info is shown, so devices
aren't sent every file again). Files that have a camera already are skipped, so a run stopped with Ctrl+C continues
where it was. It prints every camera model with its files, how many were imported and their years (what the user
marks their cameras from), and how many photos and videos have no camera tags. It needs libvips in the script; without
it, it stops and says to set `vips_as_program`.

**`go run ./scripts/fix-sources --user hen --dry-run`** runs the rule (`media.SourceOf`, with the user's camera
marks and the folder kinds counted once for the run) over every file and compares its answer with what each sidecar has on disk:

- It prints how many files go from each source to each (`other → camera: 28,900`, `whatsapp → folder:whatsapp:
  1,250`), with the top folders each came from (`importedFrom`'s first five folders, the device's `deviceFolder`, or
  the first of `folders`), the screenshots whose app it sets, **what stays `other`**, by folder, and the ids it would
  change in `settings.json`'s `hidden.sources` (`whatsapp → folder:whatsapp`, `folder:Telegram → folder:telegram`).
  Folder kinds written in another case (`folder:Call → folder:call`) are relabelled too: only the case changes.
- `--list <before>:<after>` (`--list other:camera`) prints up to 20 files of one change, to look at.
- **A dry run writes nothing at all**: the data folder is opened to read only (`media.OpenStoreReadOnly`), so no
  folder is made, `.cache/index.json` is read but not saved, no turn is taken (not even `.cache/write.lock`), and
  nothing is journaled. It is safe against the live data folder while the server runs.

**A real run** (`go run ./scripts/fix-sources --user hen`) writes, one turn and one rewrite per file
(`Store.SetLabels`), `facts.source` and `facts.screenshotApp` where they change, and `correctedAt`, so each file comes
once again in the change feed; `sentFrom` gets the source the file had, when it had none. Notes, nudity, privacy and
the original are never touched. A rewritten sidecar has the app under `screenshotApp`; one the run doesn't change
keeps it under `app`. It also writes `settings.json`'s `hidden.sources` with the new ids, and nothing else there
(the server reads `settings.json` at start, and reads the old ids as the new ones anyway). Each file is decided again
in its turn from what is on disk then, so a file a device changed meanwhile is decided by what it has now. Running it
again changes nothing.

**Every real run writes a journal**, `relabels/<UTC time>.tsv` (`relabels/2026-10-27T134009Z.tsv`) at the data
folder's root: not under `.cache`, which is what can be rebuilt and what the copies leave out, while the journal is the
only way back. After two comment lines (the second is the command that undoes it) and a header, one tab-separated line
per value changed, written and synced before the change it records, so a run stopped midway can still be undone:

```
<sha256>	source	other	camera
<sha256>	screenshotApp		Bumble
<sha256>	key	app	screenshotApp            the key the screenshot's app is written under
settings.json	hidden.sources	whatsapp	folder:whatsapp
```

An empty value is none; a tab, newline or backslash in a value is written `\t`, `\n`, `\\`.

**`--undo <journal>`** puts the old values back, one turn per file, only where the field still holds the journal's
new value (a source compared as ids are, ignoring case and the old `whatsapp`), so a later correction is kept, and a
note or privacy set since stays as it is; it sets a new `correctedAt`, so devices get the old values again. In
`settings.json` it maps back only the ids the journal changed: a collection hidden since stays hidden. The undo writes
a journal of its own. The journal may be given by its path, or by its name under `relabels/`.

**`--to-old-ids`** is for going back to a server from before Oct 27, 2026: every source `folder:whatsapp` (files
uploaded or relabelled since too) is written `whatsapp`, `received` is written `camera` (an older app would file it
under Other), `call` and `recording` are written as the folder kind each came from ([Sound folders](#sound-folders);
`other` without one), and the screenshot's app is written under the old key `app`, which an older server reads; in
`settings.json`, `folder:whatsapp` becomes `whatsapp` (`received` there is left: as `camera` it would hide every camera
photo). Other folder kinds stay in lower case: an older server shows them as they are, and hid none of them. It is
journaled too, so `--undo` takes it back. The additions (`sentFrom`, `deviceFolder`, `camera`, `cameras.json`,
`sound-folders.json`) are ignored by an older server, so nothing else needs undoing; the code is undone by reverting
its commits.

**The server journals its own moves** of sound recordings the same way (`relabels/<UTC time>-sound-folders.tsv`, see
[Sound folders](#sound-folders)), so `--undo` takes one back too.

## Importing files already on the server's disk

`journal-server import` copies photos, videos and sound recordings from folders on the server's disk (old phone backups)
into a user's data folder, once each. **The server may keep running**: phones keep backing up, and imported files reach them at
once (see "Several processes on one data folder"). Run from the server folder; try `--dry-run` first (it only
counts):

```
go run . import --user hen --imported D:\Imported --not-imported "D:\Not imported" [--dry-run] [--move-other] D:\Backups "E:\Old phone"
```

- Each folder given is searched at any depth, except hidden folders (`.thumbnails`), `$RECYCLE.BIN`,
  `System Volume Information`, the data folder and the imported folder. Hidden files (Android's `.trashed-…`,
  Samsung's `.evr_recently_deleted_…`) and files that aren't photos, videos or sound recordings are counted, not
  touched. The sound formats are those found so far, more to be added as they turn up: `.m4a`, `.aac`, `.flac`,
  `.ogg`, `.opus` and `.wav`.
- Each file is hashed; one whose sha256 the data folder already has (an earlier run, a device, or another copy
  found in this run) is a **duplicate** and isn't copied. A new file is copied to `.cache/import/`, hashed again,
  and placed like an upload (month folder, safe name, sidecar), with `source` from the one rule (see [Sources](#sources)) over its name, where it was found (`importedFrom`)
  and its camera (read with vipsheader and ffprobe as its other facts are, and the user's marks in `cameras.json`
  as they were when the run started). Screenshots get their `screenshotApp` from the name, as uploads do.
- **Every source file that is done, copied or duplicate, is moved to a folder of this run inside `--imported`**,
  named by when the run started, keeping its path from the searched folder down
  (`D:\Archive\phone DCIM\Camera\x.jpg` → `D:\Imported\2026-10-20-19-15-42\phone DCIM\Camera\x.jpg`), so runs
  never mix or overwrite each other and each can be deleted once its result looks right (with the run's
  `dates.tsv` and `near-duplicates.tsv`).
- **`--delete-duplicates`** deletes a duplicate from where it was found instead of moving it to the imported folder,
  for clearing folders already imported (an earlier run's imported folder, given with a new `--imported`). It is
  deleted only when both it and the data folder's original are hashed again and have the same sha256. Otherwise it is
  moved as before: a file changed meanwhile, an original damaged in the data folder, or a WAV kept as FLAC (not the
  same bytes). Nothing in the data folder is ever deleted; the duplicate's folder is still added to the original's
  sidecar. Each deletion is logged with the original's path in the data folder. The summary gives how many and how
  many GB, and the run's `deleted-duplicates.tsv` lists each one with its size, the original's path and the sha256.
  With `--dry-run` it only counts.
- **Files that weren't imported are moved to `--not-imported`**, a separate folder so deleting an imported run
  never deletes them: `<not-imported>\<run time>\<why>\phone DCIM\…`, with `<why>` one of `no date`, `failed`,
  `near-duplicates` (waiting for `--review`), `same picture` (a copy of a photo in the journal), and with `--move-other` also `not photos or videos` and `hidden`
  (`.trashed-…`); off by default, so searching a whole drive never moves its other files. The run's
  `not-imported.tsv` lists each with its reason, where it was found and where it is now. Only files that can't
  be moved stay where they are (`left-where-they-are.tsv`). Running again continues where it stopped (also after
  Ctrl+C); neither folder is ever searched.
- **Folders left empty are deleted** at the end of a run (not a dry run): every folder in the searched folders with
  nothing left in it, deepest first. A folder with anything in it (a hidden file too) stays, and so do hidden folders,
  the folders never searched and the searched folders themselves. The summary says how many.
- **Several imports may run at once**, next to the server (different source folders, a cloud import, `--review`);
  each claims its own run folder (`…-2` when two start in the same second), and the review list is changed by one
  at a time. See "Several processes on one data folder".
- **Files are read several at a time, then decided one at a time, largest first**, so the original of a photo
  goes in before its smaller copies (found to be the same picture), whatever order they were read in. An
  identical copy of a waiting near-duplicate is moved to the imported folder as its duplicate; its folder is
  kept with the waiting photo, which is decided on once.
- **Files are only copied**, byte for byte (the copy's sha256 is checked); nothing is written into them. What is
  read from them goes in the sidecar, like an upload's facts.
- **Dates come from the file name first** (`20251202_222720.mp4`, `PIC_20251202_192632357.jpg`,
  `Screenshot_20251201_093154_App.png`): the metadata is used only when it shows the same local time (it adds the
  offset) or when the name has no date. For photos that is EXIF `DateTimeOriginal` with `OffsetTimeOriginal`, read
  with `vipsheader`, or from the file itself for DNG (vipsheader shows no EXIF for them). For videos it is Apple's
  `com.apple.quicktime.creationdate`, or ffprobe's `creation_time` (UTC), from which the offset is worked out against
  the name's local time. A time without an offset is in the server machine's time zone. Name and metadata more
  than a day apart are listed in `dates.tsv`. Files with no date stay where they are.
- **Sound recordings** (`audio.go`) are dated by their name: `recording-20220925-195923.flac` (what follows a `~` is
  not when it ended), `20250207 152917 12.aac`, `2020-04-10 00.02.41.ogg`, `PTT-20250208-WA0004.opus` (noon), and
  Samsung's calls, `Call recording <contact or number>_250206_142813.m4a` (also `הקלטת שיחה …` and `שיחה …`), which
  give `call` too. Android writes a recording's `creation_time` when it stops, so the start is that less the length;
  when it shows the name's local time, it gives the offset (Samsung also writes `com.samsung.android.utc_offset`).
  Without a date in the name, that start is used; without either, the file goes to `no date`. One ffprobe can't
  read (Samsung's newer `שיחה …` calls copied before they were finished have no `moov`) goes to `failed`. The MIME
  type is the format ffprobe finds, as some recorders write MP4 into `.aac` files. A file in a folder
  named `Call` or `Calls` with no contact in its name is a call with no one named. **A WAV is encoded as FLAC**
  with ffmpeg (metadata kept), in `.encoding` inside the run's not-imported folder, and the FLAC is imported; the WAV
  is then moved to the imported folder like any original. The summary counts recordings, calls and voice messages,
  and the WAVs kept as FLAC. Sound recordings have no dHash.
- Width and height (upright), length, and GPS location (EXIF, or a video's ISO 6709 `location` tag) are read too.
- **Folders are kept as clues.** The data folder stays arranged by date (`media/YYYY/YYYY-MM/`); the folder each
  file was found in, from the searched folder down (`phone DCIM/Flowers`, `phone DCIM/2026-06/2025`), goes in the
  sidecar's `folders`, as found. A duplicate adds its folder to the copy already in the data folder (often the
  copy kept in an album is the duplicate), and so does a near-duplicate skipped on the review page. Only the
  sidecar is rewritten. `--backfill-folders <folder>…` adds the folders of files looked at by runs from before
  this, from `.cache/source-hashes.tsv`.
- **Near-duplicates** (photos that look alike but aren't the same bytes) are found by **dHash** (the photo
  shrunk by libvips to 9×8 grey pixels, one bit per pair of neighbors): those within `--near` bits (default 8)
  of a photo in the data folder or imported before, up to 8 of them, closest first. Looking alike is not enough
  to hold a photo back: the **same-picture check** (`same.go`) tells a copy (resized, recompressed, its EXIF
  changed) from another shot (a burst, a second try):
  - **Same camera, another moment.** When both have the same EXIF `Make` and `Model` and a `DateTimeOriginal`,
    photos taken more than 10 ms apart are two shots. The milliseconds come from `SubSecTimeOriginal`, or from
    the name (`20260120_081253_035.jpg`, `PIC_20251202_192632357.jpg`); without them, a different second is
    enough. Without camera tags on both (WhatsApp strips them) the pixels decide.
  - **Names of two shots.** A copy keeps its name, give or take a mark (`(1)`, ` (2)`, `-נערכה` or `-edited`,
    `~20230328-021353`, `_saved`). Names with a date and time that differ (more than 10 ms when both have
    milliseconds) are two shots, such as two screenshots of one app. Names alike but for their digits are a
    camera's numbers for two shots (`DSC_000429` / `DSC_000430`, `…_084736_05` / `…_03`). WhatsApp's names are
    left out: it numbers every file it saves, so a photo sent twice has two numbers.
  - **Same shape.** Width-to-height ratios more than 1% apart (a crop) are two pictures.
  - **Same pixels.** Both are shrunk to 64×64 grey and compared (PSNR): 35 dB or more is the same picture, 28
    to 35 not sure, less another shot.

  **Another shot is imported.** **The same picture, no larger than the one in the journal, is not**: it goes to
  `<not-imported>\<run time>\same picture\…`, and its folders are added to that photo's. **A larger copy of
  it, or a pair the check isn't sure of, is left where it is** and added to `<imported>/review.json` (with
  `why` and `score`); `--review` opens a page on this machine showing each next to the photo it looks like,
  with both photos' facts (rows that differ highlighted), to **import it too** or **skip it** (moved to the
  imported folder like a duplicate; decisions are logged in that run folder's `review-decisions.tsv`;
  `review.json` stays at the top of `--imported`, across runs). `near-duplicates.tsv` lists every pair with the
  pixels' score, the dHash distance, the decision and why, sorted by score so the pairs near the thresholds sit
  together. **`--recheck [--dry-run]`** decides again, with the check, on every photo waiting in `review.json`
  (those held back before it, when looking alike was enough, too): other shots are imported and moved to the
  imported folder, the same pictures to `same picture`, and the rest keep waiting. The dHash of every photo in
  the data folder is kept in `.cache/dhash.tsv` (by sha256), and the sha256 of every file looked at in
  `.cache/source-hashes.tsv` (by path, size and modified time), so later runs don't redo them. Each line is
  written as soon as its file is hashed, so a run stopped halfway (Ctrl+C) loses none of it. A file the import moves
  to the imported or not-imported folder is added there too, so importing that folder later (to clear it with
  `--delete-duplicates`, say) reads none of it again; only a file about to be deleted is read once more, to be
  sure. Videos have no dHash.

### Importing from Google Drive and OneDrive

```
go run . import --user hen --imported D:\Imported --not-imported "D:\Not imported" --cloud gdrive,onedrive --temp D:\CloudTemp [--dry-run] [--batch-gb 20]
```

Through **rclone** (a separate program: `winget install Rclone.Rclone`, `brew install rclone`). The first time for
each service, rclone opens the browser to sign in, with **read-only** access (remotes `journal-gdrive` and
`journal-onedrive` in rclone's own config); nothing in the cloud is ever changed. Then:

- Every photo and video is listed (`rclone lsjson --hash`). Files handled by earlier runs are skipped
  (`.cache/cloud-seen.tsv`, by cloud path, size and modified time, which only tells whether a file changed). On
  **Google Drive**, which reports each file's sha256, a file the data folder already has is **not downloaded**:
  its folder is added to the copy there.
- The rest are downloaded to `--temp` in batches of about `--batch-gb`, largest first, and imported like files on
  disk (same dates, duplicates, near-duplicates, folders: `Google Drive/Photos/2019 Italy`). `importedFrom` is the
  cloud path (`Google Drive:Photos/2019 Italy/x.jpg`). Each file is then **deleted from `--temp`**; one not
  imported is moved to `--not-imported` as usual.
- **Every file's outcome is appended to `<imported>/cloud-log.tsv`**: time, result (imported, duplicate, not
  imported, near-duplicate waiting for review, download failed), cloud path, sha256, its path in the data folder.
  Failed downloads are tried again next run.
- `--dry-run` only lists: how many would be downloaded, and how many Google Drive files are already in the data
  folder. Ctrl+C stops; files already downloaded stay in `--temp` and the next run imports them.
- Google Photos can't be read by programs since March 2025: use Google Takeout, then import its folders.

## Several processes on one data folder

The server, `journal-server import` (one or more at once), `scripts/scan-nudity`, `scripts/read-cameras` and `scripts/fix-sources` may all have the same data folder
open. Each keeps the index in memory, so they **take turns** at the few steps that change it (`media/turns.go`):
placing a file (a finished upload, an import), and rewriting a sidecar (folders, a scan's answer, a corrected source).

- A turn holds the exclusive lock on `.cache/write.lock` (the operating system's file lock, dropped if the process
  dies). It first catches up with what the others did, from `.cache/write-journal.tsv` (`<sha256>\t<path>` per file
  placed or sidecar rewritten), then checks again that the file is new, picks its name and writes, and appends its
  own lines. A turn takes milliseconds: copying and hashing an import, or receiving an upload, happen before it.
- So a file is stored once even when a phone and an import bring it at the same moment (the second finds it
  there: `MediaExists`, or a duplicate), and two files of the same name never overwrite each other.
- Outside turns a store catches up before answering about the whole folder (`missingMedia`, `startUpload`,
  `changes`, `storageUsage`): an imported file reaches the phones in their next change feed, and a feed position
  can't pass a file placed by another process. A scan's `scannedAt` is the time of its turn, for the same reason.
- The journal only grows (about 100 bytes a file); a store opened later starts reading at its end, as the sidecars
  already hold everything before it.

## Timeouts

The server has no overall read or write timeout, because a piece on mobile data or a long video
stream takes as long as it takes. Instead: headers must arrive within 10 s; GraphQL requests get
30 s to arrive and 2 min to be answered; each upload piece gets 10 min to arrive.

## What the server can do

`query serverInfo { api version search previews posters nudityScan }` says what works on this server, so an app
shows only that: `search` (text search is on), `previews` (libvips is installed), `posters` (ffmpeg is installed), `videoFrames` (`frame=first` and `/media/{sha256}/frame`),
`nudityScan` (new files are scanned for nudity, so hiding nudity works), `audio` (sound recordings can be in the library), `cameras` (cameras are read: `Media.camera`, `cameras`, `setCamera`), `tuckedAway` (`setTucked`), `notes` (`setNote`, `Media.note`), `soundFolders` (folder kinds are in lower case and named by `folderNames`; `soundFolders` and `setSoundFolder`), `talk` (`talkInvite`, and `startUpload` takes `withoutLocation`), the
server's build (`version`: commit and date, or `dev`), and `api`, a number raised when a change needs newer apps
(1 today). An app asks once when it connects, rather than learning from errors.

## Errors

A GraphQL error a device should act on carries a code in `extensions.code`; the message is for people. Other errors
(a client bug, a server problem) have no code, and an app shows them as a server problem.

| Code | When | What the device does |
|---|---|---|
| `UNAUTHORIZED` | No client certificate for a field that needs one | Register again |
| `NO_DATA_FOLDER` | The user has no `data_folder` in `config.json` | Tell the user; the server's owner must set it |
| `INVALID_ARGUMENT` | An argument is over its limit (hashes, limit, offset, wait, years) or malformed | A client bug: fix the app |
| `SEARCH_OFF` | Text search is off on this server (`serverInfo.search` says so beforehand) | Hide search |
| `WITHHELD` | This device is kept from private files, so it can't unmark them | Tell the user |
| `INDEXING_OFF` | The server reads no files for indexes (no model), so there is no run to start (`serverInfo.indexing` says so beforehand) | Hide On your server |

The media routes answer with HTTP status codes instead, listed with each route above.

## Connections

The server offers **HTTP/2** and still speaks HTTP/1.1 (`tlsConfigFor` in `serve.go`). A device keeps one
connection, with one mTLS handshake (a signature in its secure hardware), and fetches previews, pages of the feed
and upload pieces side by side on it; OkHttp and URLSession choose it by themselves. An upload piece may have
3 MB in flight before the server acknowledges it (HTTP/2 flow control; Go's default of 1 MB would cap a piece at
about 20 MB/s over a 50 ms link). Idle connections are closed after 2 minutes.
