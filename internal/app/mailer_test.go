package app

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// fakeKey is a placeholder, never a real credential.
const fakeKey = "re_test_fake"

func TestResendMailerRequestShape(t *testing.T) {
	var gotAuth, gotType, gotMethod string
	var body map[string]any
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth, gotType, gotMethod = r.Header.Get("Authorization"), r.Header.Get("Content-Type"), r.Method
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &body)
		w.WriteHeader(200)
		_, _ = w.Write([]byte(`{"id":"abc"}`))
	}))
	defer ts.Close()

	m := NewResendMailer(fakeKey, "Termiyou <noreply@example.com>")
	if m == nil {
		t.Fatal("mailer must be enabled with key and sender")
	}
	m.url = ts.URL
	err := m.Send(context.Background(), Mail{To: "guest@example.com", Subject: "Hi", HTML: "<p>x</p>", Text: "x"})
	if err != nil {
		t.Fatal(err)
	}
	if gotMethod != "POST" || gotAuth != "Bearer "+fakeKey || gotType != "application/json" {
		t.Fatalf("request: %s %q %q", gotMethod, gotAuth, gotType)
	}
	to, _ := body["to"].([]any)
	if body["from"] != "Termiyou <noreply@example.com>" || len(to) != 1 || to[0] != "guest@example.com" ||
		body["subject"] != "Hi" || body["html"] != "<p>x</p>" || body["text"] != "x" {
		t.Fatalf("body: %v", body)
	}
}

func TestResendMailerErrorHidesKey(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(403)
		_, _ = w.Write([]byte(`{"message":"bad key ` + fakeKey + `"}`))
	}))
	defer ts.Close()
	m := NewResendMailer(fakeKey, "noreply@example.com")
	m.url = ts.URL
	err := m.Send(context.Background(), Mail{To: "a@example.com"})
	if err == nil || !strings.Contains(err.Error(), "403") || strings.Contains(err.Error(), fakeKey) {
		t.Fatalf("error must carry the status and not the key: %v", err)
	}
}

func TestResendMailerDisabledWithoutConfig(t *testing.T) {
	if NewResendMailer("", "a@example.com") != nil || NewResendMailer(fakeKey, "") != nil {
		t.Fatal("mailer must be disabled when the key or sender is missing")
	}
}

func TestNormalizePublicURL(t *testing.T) {
	cases := []struct {
		in, out string
		ok      bool
	}{
		{"", "", true},
		{"https://t.example.com/", "https://t.example.com", true},
		{"http://127.0.0.1:8000", "http://127.0.0.1:8000", true},
		{"http://localhost:8000/", "http://localhost:8000", true},
		{"http://t.example.com", "", false},
		{"ftp://t.example.com", "", false},
		{"https://", "", false},
	}
	for _, c := range cases {
		got, err := NormalizePublicURL(c.in)
		if (err == nil) != c.ok || got != c.out {
			t.Errorf("%q: got %q, %v", c.in, got, err)
		}
	}
}
