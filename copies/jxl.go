package copies

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"regexp"
	"strings"

	"github.com/journal/server-go/media"
)

// A JPEG kept as JPEG XL in the data folder (docs/media.md, "JPEG XL") leaves the copy too, once the copy has the
// JPEG XL (the owner's choice, Oct 28, 2026): the one thing a copy deletes. Only when it really is the same file:
// the copy's JPEG has the sha256 the JPEG XL's encodedFrom names, and the copy's JPEG XL, decoded with libjxl, makes
// that JPEG byte for byte. Without libjxl, or when either check fails, the JPEG stays.
// A Talk preview leaves the copy likewise once the copy has its original (dropReplaced).

// dropJPEG deletes from the copy the JPEG that item, a JPEG XL already in the copy, was kept from, and its sidecar;
// it returns the bytes freed (0 when the copy has no such JPEG). names caches the copy's month folders' file names for
// one pass.
func (c *Copier) dropJPEG(item media.Item, names map[string][]string) (int64, error) {
	from := item.Sidecar.Facts.EncodedFrom
	c.mu.Lock()
	done := c.dropped[from.Sha256]
	c.mu.Unlock()
	if done {
		return 0, nil
	}
	rel, err := c.findJPEG(item, names)
	if err != nil || rel == "" {
		if err == nil {
			c.markDropped(from.Sha256)
		}
		return 0, err
	}
	if hasher, ok := c.dest().(remoteHasher); ok {
		// On a peer, the host hashes both: downloading them to decode would cost twice their size. The JPEG XL was
		// checked to make the JPEG byte for byte on this server, when it was made.
		if sum, size, err := hasher.Sha256(rel); err != nil {
			return 0, err
		} else if sum != from.Sha256 || size != from.Size {
			return 0, fmt.Errorf("%s stays in the copy: its bytes aren't the JPEG %s was kept from", rel, item.Path)
		}
		if sum, _, err := hasher.Sha256(item.Path); err != nil {
			return 0, err
		} else if sum != item.Sha256() {
			return 0, fmt.Errorf("%s stays in the copy: the copy's %s isn't the JPEG XL", rel, item.Path)
		}
		return c.removeJPEG(rel, from.Sha256, from.Size)
	}
	if c.store.JXL == nil {
		return 0, fmt.Errorf("%s stays in the copy beside its JPEG XL: %w", rel, media.ErrNoJXL)
	}
	if sum, size, err := hashOf(c.dest(), rel); err != nil {
		return 0, err
	} else if sum != from.Sha256 || size != from.Size {
		return 0, fmt.Errorf("%s stays in the copy: its bytes aren't the JPEG %s was kept from", rel, item.Path)
	}
	jxl, err := readAll(c.dest(), item.Path)
	if err != nil {
		return 0, err
	}
	if sum := sha256.Sum256(jxl); hex.EncodeToString(sum[:]) != item.Sha256() {
		return 0, fmt.Errorf("%s stays in the copy: the copy's %s isn't the JPEG XL", rel, item.Path)
	}
	jpeg, err := c.store.JXL.ToJPEG(jxl)
	if err != nil {
		return 0, fmt.Errorf("%s stays in the copy: the copy's JPEG XL doesn't make it: %w", rel, err)
	}
	if sum := sha256.Sum256(jpeg); hex.EncodeToString(sum[:]) != from.Sha256 || int64(len(jpeg)) != from.Size {
		return 0, fmt.Errorf("%s stays in the copy: the copy's JPEG XL doesn't make it byte for byte", rel)
	}
	return c.removeJPEG(rel, from.Sha256, from.Size)
}

// dropReplaced deletes from the copy a file that gave way to item in the data folder (a Talk preview, or a photo without
// its location; docs/talk.md), once the copy's item is whole. It returns the bytes freed, 0 when the copy has no such
// file.
func (c *Copier) dropReplaced(item media.Item, r media.ReplacedFile) (int64, error) {
	c.mu.Lock()
	done := c.dropped[r.Sha256]
	c.mu.Unlock()
	if done || r.Path == "" {
		return 0, nil
	}
	if sha, err := c.sidecarSha(r.Path + ".json"); errors.Is(err, fs.ErrNotExist) || err == nil && sha != r.Sha256 {
		c.markDropped(r.Sha256) // never copied, dropped before, or another file has its name now
		return 0, nil
	} else if err != nil {
		return 0, err
	}
	hash := func(rel string) (string, int64, error) { return hashOf(c.dest(), rel) }
	if hasher, ok := c.dest().(remoteHasher); ok {
		hash = hasher.Sha256
	}
	if sum, _, err := hash(item.Path); err != nil {
		return 0, err
	} else if sum != item.Sha256() {
		return 0, fmt.Errorf("it stays in the copy: the copy's %s, which replaced it, isn't whole", item.Path)
	}
	return c.removeJPEG(r.Path, r.Sha256, r.Size)
}

// Holds reports whether the copy has item, and its sidecar, as the data folder does.
func (c *Copier) Holds(item media.Item) bool {
	if c.Ready() != nil {
		return false
	}
	if needed, err := c.originalNeeded(item); err != nil || needed {
		return false
	}
	needed, err := c.smallNeeded(item.Path + ".json")
	return err == nil && !needed
}

// remoteHasher is a target that hashes its own files (a peer).
type remoteHasher interface {
	Sha256(path string) (string, int64, error)
}

// removeJPEG deletes the checked JPEG (or replaced file) at rel from the copy: its sidecar first, as the data folder does, so what a
// stop leaves is a file no sidecar names.
func (c *Copier) removeJPEG(rel, sha string, size int64) (int64, error) {
	if err := c.dest().Remove(rel + ".json"); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return 0, err
	}
	if err := c.dest().Remove(rel); err != nil {
		return 0, err
	}
	c.markDropped(sha)
	return size, nil
}

func (c *Copier) markDropped(sha string) {
	c.mu.Lock()
	c.dropped[sha] = true
	c.mu.Unlock()
}

// copySuffix is the " (2)" a name gets when the folder has it already.
var copySuffix = regexp.MustCompile(` \(\d+\)$`)

// findJPEG is where in the copy the JPEG item was kept from is (relative, with forward slashes), or "": in the JPEG
// XL's month folder, named as it was (the JPEG XL took its name, .jxl), told by its sidecar's sha256.
func (c *Copier) findJPEG(item media.Item, names map[string][]string) (string, error) {
	dir := path.Dir(item.Path)
	listed, ok := names[dir]
	if !ok {
		files, err := c.dest().List(dir)
		if err != nil {
			return "", err
		}
		for _, f := range files {
			listed = append(listed, path.Base(f.Path))
		}
		names[dir] = listed
	}
	stem := strings.ToLower(copySuffix.ReplaceAllString(strings.TrimSuffix(path.Base(item.Path), path.Ext(item.Path)), ""))
	for _, name := range listed {
		lower := strings.ToLower(name)
		if !strings.HasPrefix(lower, stem) || !media.IsJPEG(name, "") {
			continue
		}
		rel := dir + "/" + name
		if sha, err := c.sidecarSha(rel + ".json"); err == nil && sha == item.Sidecar.Facts.EncodedFrom.Sha256 {
			return rel, nil
		}
	}
	return "", nil
}

// sidecarSha is the sha256 a sidecar in the copy names.
func (c *Copier) sidecarSha(path string) (string, error) {
	data, err := readAll(c.dest(), path)
	if err != nil {
		return "", err
	}
	var sidecar struct {
		Sha256 string `json:"sha256"`
	}
	if err := json.Unmarshal(data, &sidecar); err != nil {
		return "", err
	}
	return sidecar.Sha256, nil
}
