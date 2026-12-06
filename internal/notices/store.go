package notices

import (
	"context"
	"time"

	"github.com/overfin/server/internal/store"
)

// Store is what this package uses of Overfin's database (a *store.Store):
// only that, so what it can reach shows here.
type Store interface {
	LanguageOf(ctx context.Context, a *store.Account) (string, error)
	Languages(ctx context.Context) (offered []string, def string, set bool, err error)
	NoticeSecret(ctx context.Context) (secret []byte, ok bool, err error)
	NoticeSent(ctx context.Context, accountID string, kind string, expires time.Time, at time.Time) error
	NoticeSettings(ctx context.Context) (store.NoticeSettings, error)
	NoticesDue(ctx context.Context, kind string, from time.Time, until time.Time) ([]*store.Account, error)
	Profiles(ctx context.Context, accountID string) ([]*store.Profile, error)
	UserBySubject(ctx context.Context, subject string) (*store.User, error)
	Users(ctx context.Context) ([]store.User, error)
}
