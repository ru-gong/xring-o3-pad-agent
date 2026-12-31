package downstream

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
)

func TestSCMIndependentDCRPKCEAndRotation(t *testing.T) {
	var auths, exchanges atomic.Int32
	var expected atomic.Value
	const redirect = "http://127.0.0.1:38411/callback"
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" {
			t.Error("must not borrow an account")
		}
		w.Header().Set("Content-Type", "application/json")
		origin := "https://" + r.Host
		switch r.URL.Path {
		case "/.well-known/oauth-protected-resource/mcp":
			fmt.Fprintf(w, `{"resource":"%[1]s/mcp","authorization_servers":["%[1]s"]}`, origin)
		case "/.well-known/oauth-authorization-server":
			fmt.Fprintf(w, `{"issuer":"%[1]s","authorization_endpoint":"%[1]s/oauth/authorize","registration_endpoint":"%[1]s/oauth/register","token_endpoint":"%[1]s/oauth/token","code_challenge_methods_supported":["S256"]}`, origin)
		case "/oauth/register":
			auths.Add(1)
			var data map[string]any
			if e := json.NewDecoder(r.Body).Decode(&data); e != nil || data["client_name"] != "Yingtian Bridge" || data["scope"] != "read" || data["token_endpoint_auth_method"] != "none" {
				t.Errorf("invalid native %v", data)
			}
			fmt.Fprintf(w, `{"client_id":"independent","redirect_uris":["%s"],"token_endpoint_auth_method":"none"}`, redirect)
		case "/oauth/token":
			if r.Method != "POST" || r.FormValue("client_id") != "independent" || r.FormValue("resource") != origin+"/mcp" {
				t.Error("not bound to client and resource")
			}
			id := exchanges.Add(1)
			switch id {
			case 1:
				digest := sha256.Sum256([]byte(r.FormValue("code_verifier")))
				if r.FormValue("code") != "example" || r.FormValue("redirect_uri") != redirect || r.FormValue("grant_type") != "authorization_code" || base64.RawURLEncoding.EncodeToString(digest[:]) != expected.Load().(string) {
					t.Error("PKCE mismatch")
				}
			case 2:
				if r.FormValue("grant_type") != "refresh_token" || r.FormValue("refresh_token") != "REFRESH1" {
					t.Error("wrong refresh request")
				}
			default:
				t.Error("unexpected exchange")
			}
			fmt.Fprintf(w, `{"token_type":"Bearer","scope":"read","access_token":"ACCESS%[1]d","refresh_token":"REFRESH%[1]d","expires_in":600}`, id)
		default:
			t.Error("unexpected route")
		}
	})
	srv := httptest.NewTLSServer(h)
	defer srv.Close()
	cfg := OAuthConfig{Endpoint: srv.URL + "/mcp", RedirectURI: redirect, CAPEM: caPEM(srv)}
	ctx := context.Background()
	flow, e := BeginOAuth(ctx, cfg)
	if e != nil {
		t.Fatal(e)
	}
	u, e := url.Parse(flow.URL)
	if e != nil {
		t.Fatal(e)
	}
	q := u.Query()
	if q.Get("resource") != cfg.Endpoint || q.Get("redirect_uri") != redirect || q.Get("client_id") != "independent" || q.Get("scope") != "read" || q.Get("state") == "" || q.Get("code_challenge_method") != "S256" || q.Has("code_verifier") {
		t.Fatal("auth URL shape")
	}
	expected.Store(q.Get("code_challenge"))
	cb := redirect + "?state=" + q.Get("state") + "&code=example"
	for _, bad := range []string{strings.Replace(cb, "38411", "38412", 1), cb + "&code=z", cb + "#fragment", cb + "&state=bad", strings.Replace(cb, q.Get("state"), "wrong", 1), cb + "&error=access_denied"} {
		if _, e = flow.Complete(ctx, bad); e == nil {
			t.Fatal("accepted invalid callback")
		}
	}
	issued, e := flow.Complete(ctx, cb)
	if e != nil || issued.RefreshToken != "REFRESH1" || issued.AccessToken != "ACCESS1" {
		t.Fatal("exchange", e)
	}
	if _, e = flow.Complete(ctx, cb); e == nil {
		t.Fatal("callback replay")
	}
	cfg.ClientID = flow.ClientID
	issued, e = Refresh(ctx, cfg, issued.RefreshToken)
	if e != nil || issued.RefreshToken != "REFRESH2" || issued.ExpiresIn != 600 || auths.Load() != 1 || exchanges.Load() != 2 {
		t.Fatal("rotation", e)
	}
	if _, e = BeginOAuth(ctx, cfg); e != nil || auths.Load() != 1 {
		t.Fatal("re-registered native client", e)
	}
}

func TestOAuthBoundary(t *testing.T) {
	for _, cb := range []string{"http://0.0.0.0:5000/callback", "http://127.0.0.1:5000/callback?other=1", "http://127.0.0.1/callback", "https://example.invalid/callback"} {
		if _, e := BeginOAuth(context.Background(), OAuthConfig{Endpoint: "https://unused.invalid/mcp", RedirectURI: cb}); e == nil {
			t.Errorf("accepted %s", cb)
		}
	}
	var requests atomic.Int32
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		fmt.Fprintf(w, `{"resource":"https://%s/mcp","authorization_servers":["https://different.invalid"]}`, r.Host)
	}))
	defer srv.Close()
	if _, e := BeginOAuth(context.Background(), OAuthConfig{Endpoint: srv.URL + "/mcp", RedirectURI: "http://127.0.0.1:34341/callback", CAPEM: caPEM(srv)}); e == nil || requests.Load() != 1 {
		t.Fatal("trusted another issuer")
	}
}
