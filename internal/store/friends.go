package store

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
)

// Friends share the administrator's bucket, each in a folder of their own:
//
//	<prefix>people/<friend id>/
//
// Each friend gets an IAM user whose only permissions are on that folder, so
// their access key cannot read, change or list anything else in the bucket.
// Inside the folder the friend's app keeps a complete Termiyou store (account
// list, vault, keys), encrypted with the friend's own key on their device:
// the administrator can delete the folder but cannot read it.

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

// Friend is one person who uses a folder of the administrator's bucket.
type Friend struct {
	ID          string    `json:"id"`
	Email       string    `json:"email"`
	Folder      string    `json:"folder"`
	IAMUser     string    `json:"iamUser"`
	AccessKeyID string    `json:"accessKeyId"`
	CreatedAt   time.Time `json:"createdAt"`
}

var (
	friendIDRe = regexp.MustCompile(`^[0-9a-f]{16}$`)
	arnRe      = regexp.MustCompile(`^arn:aws[a-z-]*:iam::[0-9]{12}:policy/[A-Za-z0-9+=,.@_/-]{1,512}$`)
)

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

// FriendFolder is the folder of a friend inside the administrator's prefix.
func FriendFolder(adminPrefix, id string) string {
	pre := strings.TrimLeft(adminPrefix, "/")
	if pre != "" && !strings.HasSuffix(pre, "/") {
		pre += "/"
	}
	return pre + "people/" + id + "/"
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

func newFriendID() (string, error) {
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

// ProvisionFriend creates the IAM user, folder policy and access key for a
// friend of the bucket in admin. It returns the friend record and the bucket
// settings the friend's app uses. Anything created is removed again on error.
func ProvisionFriend(ctx context.Context, c *IAMClient, admin S3Settings, email, boundary string) (Friend, S3Settings, error) {
	email = NormalizeEmail(email)
	if err := ValidateEmail(email); err != nil {
		return Friend{}, S3Settings{}, err
	}
	id, err := newFriendID()
	if err != nil {
		return Friend{}, S3Settings{}, err
	}
	f := Friend{ID: id, Email: email, Folder: FriendFolder(admin.Prefix, id),
		IAMUser: "termiyou-friend-" + id, CreatedAt: time.Now().UTC()}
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
		Prefix: f.Folder, AccessKey: ak, SecretKey: sk}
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

// DeleteFriendData deletes every object in the friend's folder, using the
// administrator's bucket access.
func DeleteFriendData(ctx context.Context, p *S3Provider, f Friend) error {
	if !friendIDRe.MatchString(f.ID) || f.Folder != FriendFolder(p.Prefix, f.ID) {
		return errors.New("this friend's folder is not inside the synced folder")
	}
	keys, err := p.backend("").List(ctx, f.Folder)
	if err != nil {
		return err
	}
	for _, k := range keys {
		if !strings.HasPrefix(k, f.Folder) {
			continue
		}
		if err := p.backend(k).Delete(ctx); err != nil {
			return err
		}
	}
	return nil
}

// mergeFriends joins two friend lists by id; an entry on this device wins.
func mergeFriends(local, remote []Friend) []Friend {
	out := append([]Friend(nil), local...)
	seen := map[string]bool{}
	for _, f := range local {
		seen[f.ID] = true
	}
	for _, f := range remote {
		if !seen[f.ID] {
			out = append(out, f)
			seen[f.ID] = true
		}
	}
	return out
}
