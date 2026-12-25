package main

import (
	"context"
	"errors"
	"log"
	"net/url"
	"time"

	"github.com/journal/server-go/auth"
	"github.com/journal/server-go/copies"
	"github.com/journal/server-go/discovery"
	"github.com/journal/server-go/enroll"
	"github.com/journal/server-go/graph/model"
	"github.com/journal/server-go/media"
	"github.com/journal/server-go/peers"
	"github.com/journal/server-go/talk"
)

// The users' Talk accounts, kept in their data folders (docs/talk.md).

func openTalk(config auth.AppConfig, issuer *enroll.Issuer, library *media.Library) (*talk.Host, error) {
	registry, err := talk.OpenRegistry(config.TalkFile)
	if err != nil {
		return nil, err
	}
	return talk.NewHost(registry, issuer, library, time.Now), nil
}

// talkService is resolver.TalkService.
type talkService struct {
	host *talk.Host
	// This server's fingerprint and where it is, for the links it makes.
	self func() (string, peers.Discovery)
}

func (s talkService) Invite(user string) (*model.TalkInvite, error) {
	code, expires, err := s.host.Invite(user)
	if err != nil {
		return nil, err
	}
	fingerprint, found := s.self()
	log.Printf("User %s made an invite for their Talk account", user)
	return &model.TalkInvite{Link: talkInviteLink(code, fingerprint, found, user), Code: code, ExpiresAt: expires}, nil
}

// talkInviteLink is what a Talk invite's QR code holds: ptt://journal?code=…&id=…&key=…&address=…&user=…
func talkInviteLink(code, fingerprint string, found peers.Discovery, user string) string {
	query := url.Values{"code": {code}, "id": {discovery.FormatID(fingerprint)}, "user": {user}}
	if found.Key != "" {
		query.Set("key", found.Key)
	}
	for _, a := range found.Addresses[:min(len(found.Addresses), maxLinkAddresses)] {
		query.Add("address", a)
	}
	return "ptt://journal?" + query.Encode()
}

func (s talkService) Link(user string) *model.TalkLink {
	link, ok := s.host.Registry.Of(user)
	if !ok {
		return nil
	}
	return &model.TalkLink{Name: link.Name, AddedAt: link.AddedAt}
}

func (s talkService) Disconnect(user string) (bool, error) {
	err := s.host.Registry.Revoke(user, time.Now())
	if errors.Is(err, talk.ErrNotLinked) {
		return false, nil
	}
	if err == nil {
		log.Printf("User %s disconnected their Talk account", user)
	}
	return err == nil, err
}

// deleteReplacedHourly deletes the files that gave way to another (a Talk preview to its original), each once every copy
// of its user's data folder has the other; one whose disk or server can't be reached now is waited for.
func deleteReplacedHourly(ctx context.Context, library *media.Library, copiers func() []*copies.Copier) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Hour):
		}
		deleteReplaced(ctx, library, copiers())
	}
}

func deleteReplaced(ctx context.Context, library *media.Library, copiers []*copies.Copier) {
	for _, user := range library.Users() {
		library.Store(user).DeleteReplaced(ctx, func(item media.Item) bool {
			for _, c := range copiers {
				if c.User == user && !c.Holds(item) {
					return false
				}
			}
			return true
		})
	}
}
