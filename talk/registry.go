// Package talk lets the user's Talk server keep their Talk account in their data folder (docs/talk.md). The user makes an
// invite from the Journal app; the Talk server redeems it for a client certificate marked enroll.TalkUnit, which reaches
// only /talk/ and only that user, and there delivers the account's files and reads back what it delivered, nothing else.
package talk

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// Link is a user's connected Talk account. A user has one at a time.
type Link struct {
	Owner string `json:"owner"`
	// The Talk account, as its server names it.
	Name      string     `json:"name"`
	Serial    string     `json:"serial"`
	AddedAt   time.Time  `json:"added_at"`
	ExpiresAt time.Time  `json:"expires_at"`
	RevokedAt *time.Time `json:"revoked_at,omitempty"`
	// The certificate it renewed, accepted until Serial is first used.
	PreviousSerial string `json:"previous_serial,omitempty"`
}

// ErrNotLinked is a user without a connected Talk account.
var ErrNotLinked = errors.New("no Talk account is connected")

// Registry keeps the links in talk.json (beside devices.json).
type Registry struct {
	mu    sync.RWMutex
	path  string
	links []Link
}

type registryFile struct {
	V     int    `json:"v"`
	Links []Link `json:"links"`
}

// OpenRegistry reads path; a missing file is no links yet.
func OpenRegistry(path string) (*Registry, error) {
	r := &Registry{path: path}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return r, nil
	}
	if err != nil {
		return nil, err
	}
	var file registryFile
	if err := json.Unmarshal(data, &file); err != nil {
		return nil, fmt.Errorf("parse %s: %w", path, err)
	}
	if file.V != 1 {
		return nil, fmt.Errorf("%s: version %d isn't known", path, file.V)
	}
	r.links = file.Links
	return r, nil
}

// Of is owner's connected Talk account.
func (r *Registry) Of(owner string) (Link, bool) {
	return r.find(func(l Link) bool { return l.Owner == owner && l.RevokedAt == nil })
}

func (r *Registry) bySerial(serial string) (Link, bool) {
	return r.find(func(l Link) bool {
		return l.RevokedAt == nil && (l.Serial == serial || l.PreviousSerial != "" && l.PreviousSerial == serial)
	})
}

func (r *Registry) find(match func(Link) bool) (Link, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	for _, l := range r.links {
		if match(l) {
			return l, true
		}
	}
	return Link{}, false
}

// change edits a copy of the links and keeps it once it is saved.
func (r *Registry) change(edit func(links []Link) ([]Link, error)) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	links, err := edit(append([]Link(nil), r.links...))
	if err != nil {
		return err
	}
	data, err := json.MarshalIndent(registryFile{V: 1, Links: links}, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(r.path), "."+filepath.Base(r.path)+".*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.Write(data)
	if err == nil {
		err = tmp.Sync()
	}
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	if err := os.Rename(tmp.Name(), r.path); err != nil {
		return err
	}
	r.links = links
	return nil
}

// add keeps link as its owner's; the one they had is refused from now on.
func (r *Registry) add(link Link) error {
	return r.change(func(links []Link) ([]Link, error) {
		revoke(links, link.Owner, link.AddedAt)
		return append(links, link), nil
	})
}

func revoke(links []Link, owner string, now time.Time) (found bool) {
	for i := range links {
		if links[i].Owner == owner && links[i].RevokedAt == nil {
			links[i].RevokedAt, found = &now, true
		}
	}
	return found
}

// Revoke disconnects owner's Talk account: its certificate is refused from now on. What it delivered stays.
func (r *Registry) Revoke(owner string, now time.Time) error {
	return r.change(func(links []Link) ([]Link, error) {
		if !revoke(links, owner, now.UTC()) {
			return nil, ErrNotLinked
		}
		return links, nil
	})
}

// renewed gives the link with serial a new certificate; the old one stays usable until the new is used.
func (r *Registry) renewed(serial, next string, expires time.Time) error {
	return r.change(func(links []Link) ([]Link, error) {
		for i, l := range links {
			if l.RevokedAt == nil && l.Serial == serial {
				links[i].PreviousSerial, links[i].Serial, links[i].ExpiresAt = serial, next, expires
				return links, nil
			}
		}
		return nil, ErrNotLinked
	})
}

// used forgets the certificate a link renewed, once its new one (serial) is used.
func (r *Registry) used(serial string) error {
	return r.change(func(links []Link) ([]Link, error) {
		for i := range links {
			if links[i].Serial == serial {
				links[i].PreviousSerial = ""
			}
		}
		return links, nil
	})
}
