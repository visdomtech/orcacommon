package authclient

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestGetOAuth2Token_Success(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/oauth2/token" {
			t.Errorf("unexpected path: %s", r.URL.Path)
		}
		q := r.URL.Query()
		if got := q.Get("service_provider"); got != "SLACK" {
			t.Errorf("service_provider = %q, want SLACK", got)
		}
		if got := q.Get("usage_type"); got != "NOTIFY" {
			t.Errorf("usage_type = %q, want NOTIFY", got)
		}
		if got := q.Get("key_id"); got != "user:test@example.com" {
			t.Errorf("key_id = %q, want user:test@example.com", got)
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(OAuth2TokenResponse{
			AccessToken:  "xoxp-test-token",
			ExpiresIn:    3600,
			RefreshToken: "xoxr-refresh",
			Scopes:       "chat:write users:read",
		})
	}))
	defer srv.Close()

	c := mustNew(t, srv.URL)
	resp, err := c.GetOAuth2Token(context.Background(), "SLACK", "NOTIFY", "user:test@example.com")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if resp.AccessToken != "xoxp-test-token" {
		t.Errorf("AccessToken = %q, want xoxp-test-token", resp.AccessToken)
	}
}

func TestGetOAuth2Token_Error(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		w.Write([]byte(`{"error":"vault unavailable"}`))
	}))
	defer srv.Close()

	c := mustNew(t, srv.URL)
	_, err := c.GetOAuth2Token(context.Background(), "SLACK", "NOTIFY", "user:test@example.com")
	if err == nil {
		t.Fatal("expected error, got nil")
	}
	if errors.Is(err, ErrOAuth2CredentialGone) {
		t.Fatalf("500 should not map to ErrOAuth2CredentialGone, got: %v", err)
	}
}

func TestGetOAuth2Token_CredentialGone(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
	}{
		{"404 not found", http.StatusNotFound},
		{"401 unauthorized", http.StatusUnauthorized},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tc.status)
				w.Write([]byte(`{"error":"credential missing"}`))
			}))
			defer srv.Close()

			c := mustNew(t, srv.URL)
			resp, err := c.GetOAuth2Token(context.Background(), "SLACK", "NOTIFY", "user:test@example.com")
			if err == nil {
				t.Fatal("expected error, got nil")
			}
			if !errors.Is(err, ErrOAuth2CredentialGone) {
				t.Fatalf("expected ErrOAuth2CredentialGone, got: %v", err)
			}
			if resp != nil {
				t.Errorf("expected nil response, got: %+v", resp)
			}
		})
	}
}

func TestCheckOAuth2Credential_Connected(t *testing.T) {
	email := "user@slack.com"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(OAuth2TokenResponse{
			AccessToken: "xoxp-token",
			Email:       &email,
			Meta:        json.RawMessage(`{"user":{"id":"U12345"}}`),
		})
	}))
	defer srv.Close()

	c := mustNew(t, srv.URL)
	resp, err := c.CheckOAuth2Credential(context.Background(), "SLACK", "NOTIFY", "user:test@example.com")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if resp == nil {
		t.Fatal("expected non-nil response for connected credential")
	}
	if resp.AccessToken != "xoxp-token" {
		t.Errorf("AccessToken = %q, want xoxp-token", resp.AccessToken)
	}
}

func TestCheckOAuth2Credential_NotConnected(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		w.Write([]byte(`{"error":"credential not found"}`))
	}))
	defer srv.Close()

	c := mustNew(t, srv.URL)
	resp, err := c.CheckOAuth2Credential(context.Background(), "SLACK", "NOTIFY", "user:test@example.com")
	if err != nil {
		t.Fatalf("expected nil error for 404, got: %v", err)
	}
	if resp != nil {
		t.Errorf("expected nil response for 404, got: %+v", resp)
	}
}

func TestCheckOAuth2Credential_ServerError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		w.Write([]byte(`{"error":"db connection lost"}`))
	}))
	defer srv.Close()

	c := mustNew(t, srv.URL)
	resp, err := c.CheckOAuth2Credential(context.Background(), "SLACK", "NOTIFY", "user:test@example.com")
	if err == nil {
		t.Fatal("expected error for 500, got nil")
	}
	if resp != nil {
		t.Errorf("expected nil response for error, got: %+v", resp)
	}
}

func TestDeleteOAuth2Credential_Success(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodDelete {
			t.Errorf("method = %s, want DELETE", r.Method)
		}
		if r.URL.Path != "/oauth2/credentials" {
			t.Errorf("path = %s, want /oauth2/credentials", r.URL.Path)
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	c := mustNew(t, srv.URL)
	err := c.DeleteOAuth2Credential(context.Background(), "SLACK", "NOTIFY", "user:test@example.com")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestDeleteOAuth2Credential_Error(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		w.Write([]byte(`{"error":"credential not found"}`))
	}))
	defer srv.Close()

	c := mustNew(t, srv.URL)
	err := c.DeleteOAuth2Credential(context.Background(), "SLACK", "NOTIFY", "user:test@example.com")
	if err == nil {
		t.Fatal("expected error, got nil")
	}
}

func TestGetOAuth2AuthorizeURL_Success(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/oauth2/authorize" {
			t.Errorf("unexpected path: %s", r.URL.Path)
		}
		q := r.URL.Query()
		if got := q.Get("service_provider"); got != "SLACK" {
			t.Errorf("service_provider = %q, want SLACK", got)
		}
		if got := q.Get("usage_type"); got != "NOTIFY" {
			t.Errorf("usage_type = %q, want NOTIFY", got)
		}
		if got := q.Get("key_id"); got != "user:test@example.com" {
			t.Errorf("key_id = %q, want user:test@example.com", got)
		}
		if got := q.Get("success_url"); got != "https://app.example.com/ng/oauth2/success" {
			t.Errorf("success_url = %q, want https://app.example.com/ng/oauth2/success", got)
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(OAuth2AuthorizeResponse{
			AuthorizationURL: "https://slack.com/oauth/authorize?client_id=xxx&state=yyy",
		})
	}))
	defer srv.Close()

	c := mustNew(t, srv.URL)
	resp, err := c.GetOAuth2AuthorizeURL(context.Background(), "SLACK", "NOTIFY", "user:test@example.com", "https://app.example.com/ng/oauth2/success")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if resp.AuthorizationURL != "https://slack.com/oauth/authorize?client_id=xxx&state=yyy" {
		t.Errorf("AuthorizationURL = %q, want https://slack.com/oauth/authorize?client_id=xxx&state=yyy", resp.AuthorizationURL)
	}
}

func TestGetOAuth2AuthorizeURL_Error(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		w.Write([]byte(`{"error":"service_provider, usage_type, and key_id are required"}`))
	}))
	defer srv.Close()

	c := mustNew(t, srv.URL)
	_, err := c.GetOAuth2AuthorizeURL(context.Background(), "", "NOTIFY", "", "")
	if err == nil {
		t.Fatal("expected error, got nil")
	}
}
