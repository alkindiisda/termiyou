package store

import (
	"context"
	"errors"
	"fmt"
)

// A bucket shared by several people works like a Termiyou server on it: one
// account list (<prefix>users.json) and one folder per account
// (<prefix>users/<email>/). Every app that has the bucket settings reads and
// writes only its own account's folder and the account list; the data in a
// folder is encrypted with that account's key, so someone with access to the
// whole bucket still cannot read another person's data.
// ErrAccountInBucket is returned by AddAccounts for an email that already
// has an account in the target.
var ErrAccountInBucket = errors.New("an account with this email already exists in the bucket")

// AddAccounts copies the accounts of from into a target that already has
// accounts, as if they had signed up there: their vault and keys are created
// (never replaced) and they join the target's account list as users. Nothing
// is copied when one of the emails is already in the target.
func AddAccounts(ctx context.Context, from, to Provider) error {
	src, err := OpenIndex(ctx, from.Index())
	if err != nil {
		return err
	}
	dst, err := OpenIndex(ctx, to.Index())
	if err != nil {
		return err
	}
	for _, u := range src.List() {
		if _, ok := dst.ByEmail(u.Email); ok {
			return fmt.Errorf("%w: %s", ErrAccountInBucket, u.Email)
		}
	}
	for _, u := range src.List() {
		for _, pair := range [][2]Backend{{from.Vault(u.Email), to.Vault(u.Email)}, {from.Keys(u.Email), to.Keys(u.Email)}} {
			data, err := pair[0].Load(ctx)
			if errors.Is(err, ErrNotFound) {
				continue
			}
			if err != nil {
				return err
			}
			if vb, ok := pair[1].(VersionedBackend); ok {
				_, err = vb.SaveVersion(ctx, data, "")
			} else {
				err = pair[1].Save(ctx, data)
			}
			if err != nil {
				return fmt.Errorf("copy %s: %w", u.Email, err)
			}
		}
		if _, err := dst.CreateWithID(u.ID, u.Email, RoleUser); err != nil {
			return fmt.Errorf("add %s: %w", u.Email, err)
		}
	}
	return nil
}
