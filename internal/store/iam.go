package store

import (
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// IAMClient is a minimal client for the AWS IAM query API, enough to create
// and remove the per-friend users that may use one folder of a bucket.
type IAMClient struct {
	AccessKey    string
	SecretKey    string
	SessionToken string
	// Endpoint defaults to https://iam.amazonaws.com (IAM is global and signed
	// for us-east-1).
	Endpoint string
	Client   *http.Client
}

const iamVersion = "2010-05-08"

// IAMError is an error answer from IAM.
type IAMError struct {
	Status  int
	Code    string
	Message string
}

func (e *IAMError) Error() string {
	if e.Message == "" {
		return fmt.Sprintf("iam %s (%d)", e.Code, e.Status)
	}
	return fmt.Sprintf("iam %s: %s", e.Code, e.Message)
}

// iamNotFound reports whether err is IAM's NoSuchEntity.
func iamNotFound(err error) bool {
	var ie *IAMError
	return errors.As(err, &ie) && ie.Code == "NoSuchEntity"
}

func (c *IAMClient) call(ctx context.Context, action string, params url.Values, out any) error {
	if params == nil {
		params = url.Values{}
	}
	params.Set("Action", action)
	params.Set("Version", iamVersion)
	body := []byte(params.Encode())
	ep := c.Endpoint
	if ep == "" {
		ep = "https://iam.amazonaws.com"
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(ep, "/")+"/", strings.NewReader(string(body)))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded; charset=utf-8")
	req.ContentLength = int64(len(body))
	signV4(req, body, sigCreds{c.AccessKey, c.SecretKey, c.SessionToken}, "us-east-1", "iam")
	hc := c.Client
	if hc == nil {
		hc = &http.Client{Timeout: 30 * time.Second}
	}
	resp, err := hc.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode/100 != 2 {
		var e struct {
			Error struct {
				Code    string `xml:"Code"`
				Message string `xml:"Message"`
			} `xml:"Error"`
		}
		_ = xml.Unmarshal(data, &e)
		if e.Error.Code == "" {
			e.Error.Code = resp.Status
			e.Error.Message = snippet(data)
		}
		return &IAMError{Status: resp.StatusCode, Code: e.Error.Code, Message: e.Error.Message}
	}
	if out != nil {
		if err := xml.Unmarshal(data, out); err != nil {
			return fmt.Errorf("iam %s: %w", action, err)
		}
	}
	return nil
}

// ListUserNames returns the names of the users under the IAM path.
func (c *IAMClient) ListUserNames(ctx context.Context, path string) ([]string, error) {
	var names []string
	marker := ""
	for {
		p := url.Values{"PathPrefix": {path}}
		if marker != "" {
			p.Set("Marker", marker)
		}
		var res struct {
			Result struct {
				Users       []struct{ UserName string } `xml:"Users>member"`
				IsTruncated bool                        `xml:"IsTruncated"`
				Marker      string                      `xml:"Marker"`
			} `xml:"ListUsersResult"`
		}
		if err := c.call(ctx, "ListUsers", p, &res); err != nil {
			return nil, err
		}
		for _, u := range res.Result.Users {
			names = append(names, u.UserName)
		}
		if !res.Result.IsTruncated || res.Result.Marker == "" {
			return names, nil
		}
		marker = res.Result.Marker
	}
}

// CreateUser creates a user under path, optionally with a permissions boundary.
func (c *IAMClient) CreateUser(ctx context.Context, name, path, boundary string) error {
	p := url.Values{"UserName": {name}, "Path": {path}}
	if boundary != "" {
		p.Set("PermissionsBoundary", boundary)
	}
	return c.call(ctx, "CreateUser", p, nil)
}

// PutUserPolicy sets an inline policy on the user.
func (c *IAMClient) PutUserPolicy(ctx context.Context, user, name, doc string) error {
	return c.call(ctx, "PutUserPolicy", url.Values{"UserName": {user}, "PolicyName": {name}, "PolicyDocument": {doc}}, nil)
}

// CreateAccessKey returns a new access key id and secret for the user.
func (c *IAMClient) CreateAccessKey(ctx context.Context, user string) (string, string, error) {
	var res struct {
		Key struct {
			AccessKeyID     string `xml:"AccessKeyId"`
			SecretAccessKey string `xml:"SecretAccessKey"`
		} `xml:"CreateAccessKeyResult>AccessKey"`
	}
	if err := c.call(ctx, "CreateAccessKey", url.Values{"UserName": {user}}, &res); err != nil {
		return "", "", err
	}
	if res.Key.AccessKeyID == "" || res.Key.SecretAccessKey == "" {
		return "", "", errors.New("iam CreateAccessKey: empty key in the answer")
	}
	return res.Key.AccessKeyID, res.Key.SecretAccessKey, nil
}

// ListAccessKeys returns the access key ids of the user.
func (c *IAMClient) ListAccessKeys(ctx context.Context, user string) ([]string, error) {
	var res struct {
		Keys []struct{ AccessKeyId string } `xml:"ListAccessKeysResult>AccessKeyMetadata>member"`
	}
	if err := c.call(ctx, "ListAccessKeys", url.Values{"UserName": {user}}, &res); err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(res.Keys))
	for _, k := range res.Keys {
		ids = append(ids, k.AccessKeyId)
	}
	return ids, nil
}

// DeleteAccessKey removes one access key of the user.
func (c *IAMClient) DeleteAccessKey(ctx context.Context, user, id string) error {
	return c.call(ctx, "DeleteAccessKey", url.Values{"UserName": {user}, "AccessKeyId": {id}}, nil)
}

// DeleteUserPolicy removes an inline policy of the user.
func (c *IAMClient) DeleteUserPolicy(ctx context.Context, user, name string) error {
	return c.call(ctx, "DeleteUserPolicy", url.Values{"UserName": {user}, "PolicyName": {name}}, nil)
}

// DeleteUser removes the user. Keys and inline policies must be gone first.
func (c *IAMClient) DeleteUser(ctx context.Context, user string) error {
	return c.call(ctx, "DeleteUser", url.Values{"UserName": {user}}, nil)
}
