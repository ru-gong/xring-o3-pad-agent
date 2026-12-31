package downstream

// Independent SCM public/native OAuth client, restricted to a single trusted
// issuer + resource. Only the local administrator may invoke these APIs.
// A refresh token must never be copied from an existing client or a callback.
import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

type OAuthConfig struct {
	Endpoint    string `json:"endpoint"`
	ClientID    string `json:"clientId,omitempty"`
	RedirectURI string `json:"redirectUri"`
	Scope       string `json:"scope,omitempty"`
	CAPEM       string `json:"caPem,omitempty"`
}
type Tokens struct {
	AccessToken  string `json:"accessToken"`
	RefreshToken string `json:"refreshToken"`
	ExpiresIn    int    `json:"expiresIn"`
}
type Authorization struct {
	URL      string `json:"url"`
	ClientID string `json:"clientId"`
	mu       sync.Mutex
	state    string
	verifier string
	cfg      OAuthConfig
	until    time.Time
}

var errOAuth = errors.New("SCM 独立授权失败，请检查同源服务、客户端及回调配置")
var errState = errors.New("SCM 授权回调无效、已使用或已过期")
var errExchange = errors.New("SCM 凭据交换结果待核实，请勿自动重放旧凭据")

func authJSON(ctx context.Context, client *http.Client, target, contentType, body string, out any) error {
	method := "GET"
	if body != "" {
		method = "POST"
	}
	req, e := http.NewRequestWithContext(ctx, method, target, strings.NewReader(body))
	if e != nil {
		return errOAuth
	}
	req.Header.Set("Accept", "application/json")
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	resp, e := client.Do(req)
	if e != nil {
		return errOAuth
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 && resp.StatusCode != 201 {
		return errOAuth
	}
	const cap = 64 << 10
	b, e := io.ReadAll(io.LimitReader(resp.Body, cap+1))
	if e != nil || len(b) > cap || json.Unmarshal(b, out) != nil {
		return errOAuth
	}
	return nil
}

func (c OAuthConfig) issuer() (string, error) {
	u, e := endpoint(c.Endpoint)
	if e != nil || u.EscapedPath() != "/mcp" || c.Endpoint != "https://"+u.Host+"/mcp" {
		return "", errOAuth
	}
	if c.ClientID != "" && !safeValue(c.ClientID) {
		return "", errOAuth
	}
	if c.Scope != "" && c.Scope != "read" && c.Scope != "read write" {
		return "", errOAuth
	}
	return "https://" + u.Host, nil
}

func safeValue(s string) bool {
	return s != "" && len(s) <= 8192 && strings.IndexFunc(s, func(r rune) bool { return r < 33 || r > 126 }) < 0
}

func randomValue() string {
	var b [32]byte
	rand.Read(b[:])
	return base64.RawURLEncoding.EncodeToString(b[:])
}

// BeginOAuth uses DCR only when ClientID is empty. Bind an ephemeral loopback
// HTTP listener before calling this function. Keep the Authorization private.
func BeginOAuth(ctx context.Context, c OAuthConfig) (*Authorization, error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	origin, e := c.issuer()
	if e != nil {
		return nil, e
	}
	redirect, e := url.Parse(c.RedirectURI)
	if e != nil || redirect.Scheme != "http" || redirect.User != nil || (redirect.Hostname() != "127.0.0.1" && redirect.Hostname() != "::1") || !strings.HasPrefix(redirect.Path, "/") || strings.ContainsAny(c.RedirectURI, "?#\\") {
		return nil, errOAuth
	}
	port, e := strconv.Atoi(redirect.Port())
	if e != nil || port < 1 || port > 65535 {
		return nil, errOAuth
	}
	if c.Scope == "" {
		c.Scope = "read"
	}
	client, e := secureClient(c.CAPEM)
	if e != nil {
		return nil, e
	}
	defer client.CloseIdleConnections()
	var resource struct {
		Resource string   `json:"resource"`
		Servers  []string `json:"authorization_servers"`
	}
	if e = authJSON(ctx, client, origin+"/.well-known/oauth-protected-resource/mcp", "", "", &resource); e != nil || resource.Resource != c.Endpoint || !slices.Contains(resource.Servers, origin) {
		return nil, errOAuth
	}
	var meta struct {
		Issuer        string   `json:"issuer"`
		Authorization string   `json:"authorization_endpoint"`
		Registration  string   `json:"registration_endpoint"`
		Token         string   `json:"token_endpoint"`
		PKCE          []string `json:"code_challenge_methods_supported"`
	}
	if e = authJSON(ctx, client, origin+"/.well-known/oauth-authorization-server", "", "", &meta); e != nil || meta.Issuer != origin || meta.Authorization != origin+"/oauth/authorize" || meta.Token != origin+"/oauth/token" || !slices.Contains(meta.PKCE, "S256") {
		return nil, errOAuth
	}
	if c.ClientID == "" {
		if meta.Registration != origin+"/oauth/register" {
			return nil, errOAuth
		}
		body, _ := json.Marshal(map[string]any{"client_name": "Yingtian Bridge", "redirect_uris": []string{c.RedirectURI}, "grant_types": []string{"authorization_code", "refresh_token"}, "response_types": []string{"code"}, "application_type": "native", "token_endpoint_auth_method": "none", "scope": c.Scope})
		var reg struct {
			ID        string   `json:"client_id"`
			Redirects []string `json:"redirect_uris"`
			Auth      string   `json:"token_endpoint_auth_method"`
		}
		if e = authJSON(ctx, client, meta.Registration, "application/json", string(body), &reg); e != nil || !safeValue(reg.ID) || len(reg.Redirects) != 1 || reg.Redirects[0] != c.RedirectURI || reg.Auth != "none" {
			return nil, errOAuth
		}
		c.ClientID = reg.ID
	}
	a := &Authorization{cfg: c, ClientID: c.ClientID, state: randomValue(), verifier: randomValue(), until: time.Now().Add(10 * time.Minute)}
	hash := sha256.Sum256([]byte(a.verifier))
	args := url.Values{"response_type": {"code"}, "client_id": {c.ClientID}, "redirect_uri": {c.RedirectURI}, "resource": {c.Endpoint}, "scope": {c.Scope}, "state": {a.state}, "code_challenge_method": {"S256"}, "code_challenge": {base64.RawURLEncoding.EncodeToString(hash[:])}}
	a.URL = meta.Authorization + "?" + args.Encode()
	return a, nil
}

func (a *Authorization) Complete(ctx context.Context, callbackURL string) (Tokens, error) {
	base, raw, ok := strings.Cut(callbackURL, "?")
	q, e := url.ParseQuery(raw)
	if !ok || e != nil || base != a.cfg.RedirectURI || strings.Contains(callbackURL, "#") || len(q) != 2 || len(q["code"]) != 1 || len(q["state"]) != 1 || !safeValue(q.Get("code")) {
		return Tokens{}, errState
	}
	a.mu.Lock()
	if a.verifier == "" || time.Now().After(a.until) || subtle.ConstantTimeCompare([]byte(a.state), []byte(q.Get("state"))) != 1 {
		a.mu.Unlock()
		return Tokens{}, errState
	}
	verifier := a.verifier
	a.state = ""
	a.verifier = ""
	a.mu.Unlock()
	return exchange(ctx, a.cfg, url.Values{"grant_type": {"authorization_code"}, "code": {q.Get("code")}, "code_verifier": {verifier}, "redirect_uri": {a.cfg.RedirectURI}})
}

// Refresh rotates SCM tokens once. Caller must serialize per grant, persist
// both replacements atomically, and require new consent on ambiguous outcome.
func Refresh(ctx context.Context, c OAuthConfig, refreshToken string) (Tokens, error) {
	if !safeValue(refreshToken) {
		return Tokens{}, errOAuth
	}
	return exchange(ctx, c, url.Values{"grant_type": {"refresh_token"}, "refresh_token": {refreshToken}})
}

func exchange(ctx context.Context, c OAuthConfig, args url.Values) (Tokens, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	origin, e := c.issuer()
	if e != nil || c.ClientID == "" {
		return Tokens{}, errOAuth
	}
	client, e := secureClient(c.CAPEM)
	if e != nil {
		return Tokens{}, e
	}
	defer client.CloseIdleConnections()
	args.Set("resource", c.Endpoint)
	args.Set("client_id", c.ClientID)
	var data struct {
		Type    string `json:"token_type"`
		Access  string `json:"access_token"`
		Refresh string `json:"refresh_token"`
		TTL     int    `json:"expires_in"`
		Scope   string `json:"scope"`
	}
	if e = authJSON(ctx, client, origin+"/oauth/token", "application/x-www-form-urlencoded", args.Encode(), &data); e != nil || !strings.EqualFold(data.Type, "Bearer") || !safeValue(data.Access) || !safeValue(data.Refresh) || data.TTL <= 0 {
		return Tokens{}, errExchange
	}
	if data.Refresh == args.Get("refresh_token") || data.Access == data.Refresh {
		return Tokens{}, errExchange
	}
	for _, scope := range strings.Fields(data.Scope) {
		if scope != "read" && !(scope == "write" && c.Scope == "read write") {
			return Tokens{}, errExchange
		}
	}
	return Tokens{data.Access, data.Refresh, data.TTL}, nil
}
