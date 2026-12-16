package store

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
)

// Friends use the administrator's bucket exactly like accounts on a server
// with TERMIYOU_STORAGE=s3: they are listed in <prefix>users.json and keep
// their data in <prefix>users/<email>/. The only difference is the key: each
// friend gets an IAM user whose permissions cover that folder only, so their
// app keeps a one-account list there (account.json, see S3Provider.Account)
// instead of reading the shared users.json, which holds every email address.
// Their vault, keys and recordings are encrypted with their own key on their
// device: the administrator can delete the folder but cannot read it.

// FriendIAMPath is the IAM path of every friend user. The administrator's IAM
// credentials only need rights on users under this path.
const FriendIAMPath = "/termiyou/"

// friendPolicyName is the inline policy that grants the folder.
const friendPolicyName = "termiyou-folder"

// FriendAdmin holds the IAM credentials used to create and remove friends. It
// lives only inside the administrator's encrypted vault.
type FriendAdmin struct {
	AccessKey    string `json:"accessKey"`
	SecretKey    string `json:"secretKey"`
	SessionToken string `json:"sessionToken,omitempty"`
	// Boundary is an optional permissions boundary (policy ARN) set on every
	// friend user.
	Boundary  string    `json:"boundary,omitempty"`
	UpdatedAt time.Time `json:"updatedAt"`
}

// Friend is one account whose IAM key opens only its own folder of the bucket.
type Friend struct {
	// ID is the account id in the shared users.json.
	ID          string    `json:"id"`
	Email       string    `json:"email"`
	Folder      string    `json:"folder"`
	IAMUser     string    `json:"iamUser"`
	AccessKeyID string    `json:"accessKeyId"`
	CreatedAt   time.Time `json:"createdAt"`
}

var arnRe = regexp.MustCompile(`^arn:aws[a-z-]*:iam::[0-9]{12}:policy/[A-Za-z0-9+=,.@_/-]{1,512}$`)

// ErrFriendsNeedAWS is returned when the bucket is not on Amazon S3.
var ErrFriendsNeedAWS = errors.New("friends need a bucket on Amazon S3 (IAM creates their keys)")

// Normalize trims and validates the IAM credentials.
func (a *FriendAdmin) Normalize() error {
	a.AccessKey = strings.TrimSpace(a.AccessKey)
	a.SecretKey = strings.TrimSpace(a.SecretKey)
	a.SessionToken = strings.TrimSpace(a.SessionToken)
	a.Boundary = strings.TrimSpace(a.Boundary)
	if a.AccessKey == "" || a.SecretKey == "" {
		return errors.New("the IAM access key and secret key are required")
	}
	if len(a.AccessKey) > 256 || len(a.SecretKey) > 256 || len(a.SessionToken) > 4096 {
		return errors.New("a credential is too long")
	}
	if a.Boundary != "" && !arnRe.MatchString(a.Boundary) {
		return errors.New("the permissions boundary must be a policy ARN such as arn:aws:iam::123456789012:policy/termiyou-friends")
	}
	return nil
}

// Client returns an IAM client for these credentials.
func (a FriendAdmin) Client() *IAMClient {
	return &IAMClient{AccessKey: a.AccessKey, SecretKey: a.SecretKey, SessionToken: a.SessionToken}
}

// FriendFolder is the folder of an account, <prefix>users/<email>/, the same
// place a server keeps it.
func FriendFolder(adminPrefix, email string) string {
	pre := strings.TrimLeft(adminPrefix, "/")
	if pre != "" && !strings.HasSuffix(pre, "/") {
		pre += "/"
	}
	return pre + "users/" + NormalizeEmail(email) + "/"
}

// friendIAMUser names the IAM user of an account. IAM names are limited to 64
// characters, so it is derived from a hash of the email address.
func friendIAMUser(email string) string {
	sum := sha256.Sum256([]byte(NormalizeEmail(email)))
	return "termiyou-friend-" + hex.EncodeToString(sum[:8])
}

// FriendPolicy is the IAM policy that limits a key to one folder of a bucket.
func FriendPolicy(bucket, folder string) string {
	doc := map[string]any{
		"Version": "2012-10-17",
		"Statement": []any{
			map[string]any{
				"Sid":      "Folder",
				"Effect":   "Allow",
				"Action":   []string{"s3:GetObject", "s3:PutObject", "s3:DeleteObject"},
				"Resource": "arn:aws:s3:::" + bucket + "/" + folder + "*",
			},
			map[string]any{
				"Sid":       "ListFolder",
				"Effect":    "Allow",
				"Action":    "s3:ListBucket",
				"Resource":  "arn:aws:s3:::" + bucket,
				"Condition": map[string]any{"StringLike": map[string]any{"s3:prefix": []string{folder + "*"}}},
			},
		},
	}
	b, _ := json.Marshal(doc)
	return string(b)
}

// ProvisionFriend creates the IAM user, folder policy and access key for the
// account id/email of the bucket in admin. It returns the friend record and the
// bucket settings the friend's app uses. Anything created is removed again on
// error. The account itself is added to users.json by the caller.
func ProvisionFriend(ctx context.Context, c *IAMClient, admin S3Settings, id, email, boundary string) (Friend, S3Settings, error) {
	email = NormalizeEmail(email)
	if err := ValidateEmail(email); err != nil {
		return Friend{}, S3Settings{}, err
	}
	f := Friend{ID: id, Email: email, Folder: FriendFolder(admin.Prefix, email),
		IAMUser: friendIAMUser(email), CreatedAt: time.Now().UTC()}
	fail := func(step string, err error) (Friend, S3Settings, error) {
		_ = RevokeFriend(context.WithoutCancel(ctx), c, f)
		return Friend{}, S3Settings{}, fmt.Errorf("%s: %w", step, err)
	}
	if err := c.CreateUser(ctx, f.IAMUser, FriendIAMPath, boundary); err != nil {
		return Friend{}, S3Settings{}, fmt.Errorf("create the friend's IAM user: %w", err)
	}
	if err := c.PutUserPolicy(ctx, f.IAMUser, friendPolicyName, FriendPolicy(admin.Bucket, f.Folder)); err != nil {
		return fail("limit the friend's user to their folder", err)
	}
	ak, sk, err := c.CreateAccessKey(ctx, f.IAMUser)
	if err != nil {
		return fail("create the friend's access key", err)
	}
	f.AccessKeyID = ak
	st := S3Settings{Bucket: admin.Bucket, Region: admin.Region, Endpoint: admin.Endpoint, PathStyle: admin.PathStyle,
		Prefix: admin.Prefix, Account: email, AccountID: id, AccessKey: ak, SecretKey: sk}
	if err := st.Normalize(); err != nil {
		return fail("friend settings", err)
	}
	return f, st, nil
}

// RevokeFriend removes the friend's access keys, policy and IAM user. Parts
// that are already gone are skipped, so it can be repeated.
func RevokeFriend(ctx context.Context, c *IAMClient, f Friend) error {
	keys, err := c.ListAccessKeys(ctx, f.IAMUser)
	if iamNotFound(err) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, k := range keys {
		if err := c.DeleteAccessKey(ctx, f.IAMUser, k); err != nil && !iamNotFound(err) {
			return err
		}
	}
	if err := c.DeleteUserPolicy(ctx, f.IAMUser, friendPolicyName); err != nil && !iamNotFound(err) {
		return err
	}
	if err := c.DeleteUser(ctx, f.IAMUser); err != nil && !iamNotFound(err) {
		return err
	}
	return nil
}

// mergeFriends joins two friend lists by email; an entry on this device wins.
func mergeFriends(local, remote []Friend) []Friend {
	out := append([]Friend(nil), local...)
	seen := map[string]bool{}
	for _, f := range local {
		seen[f.Email] = true
	}
	for _, f := range remote {
		if !seen[f.Email] {
			out = append(out, f)
			seen[f.Email] = true
		}
	}
	return out
}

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
