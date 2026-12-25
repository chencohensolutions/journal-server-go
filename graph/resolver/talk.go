package resolver

import (
	"context"

	"github.com/journal/server-go/auth"
	"github.com/journal/server-go/graph/model"
)

// TalkService connects each user's Talk account (talkbackup.go in the server). Every method acts on the user named only.
type TalkService interface {
	Invite(user string) (*model.TalkInvite, error)
	// Link is the user's connected account, without what is counted in their data folder; nil when none is.
	Link(user string) *model.TalkLink
	// Disconnect reports whether an account was connected.
	Disconnect(user string) (bool, error)
}

// talkUser is the request's user, with a data folder.
func (r *Resolver) talkUser(ctx context.Context) (string, error) {
	if _, err := r.store(ctx); err != nil {
		return "", err
	}
	if r.TalkSetup == nil {
		return "", coded(CodeInvalidArgument, "this server keeps no Talk accounts")
	}
	return auth.FromContext(ctx).Username, nil
}
