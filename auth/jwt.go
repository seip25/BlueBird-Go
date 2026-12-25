package auth

import (
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/seip25/bluebird-go/config"
)

var jwtHeader = b64.EncodeToString([]byte(`{"alg":"HS256","typ":"JWT"}`))

// verifyKeys returns the keys that may have signed a token: the current one
// first, then the ones being replaced (JWT_PREVIOUS_SECRETS, APP_PREVIOUS_KEYS).
func verifyKeys() ([][]byte, error) {
	key, err := jwtKey()
	if err != nil {
		return nil, err
	}
	keys := [][]byte{key}
	for _, s := range config.List("JWT_PREVIOUS_SECRETS") {
		if len(s) >= 32 {
			keys = append(keys, []byte(s))
		}
	}
	for _, k := range previousKeys() {
		keys = append(keys, deriveFrom(k, "jwt"))
	}
	return keys, nil
}

func jwtKey() ([]byte, error) {
	// JWT_SECRET (if set) is used as-is so other services can verify tokens.
	if s := config.Get("JWT_SECRET"); len(s) >= 32 {
		return []byte(s), nil
	}
	return derive("jwt")
}

// IssueToken creates a JWT (HS256) for API clients: send it as
// "Authorization: Bearer <token>". ttl 0 = JWT_TTL or 1 hour.
func IssueToken(id Identity, ttl time.Duration) (string, error) {
	if ttl <= 0 {
		ttl = config.Duration("JWT_TTL", time.Hour)
	}
	now := time.Now()
	if id.SessionID == "" {
		id.SessionID = newSessionID()
	}
	id.IssuedAt = issuedAt(id.ID, now)
	id.ExpiresAt = now.Add(ttl).Unix()
	return SignJWT(map[string]any{
		"sub": strconv.FormatInt(id.ID, 10), "id": id.ID, "role": id.Role, "name": id.Name, "email": id.Email,
		"perms": id.Permissions, "data": id.Data, "jti": id.SessionID, "iat": id.IssuedAt, "exp": id.ExpiresAt,
		"iss": config.AppName(),
	})
}

// SignJWT signs arbitrary claims with HS256. A token with "id" or "sub" is also
// a valid login for that user: for any other use (invitations, links in a
// mail) add the claim "use", which makes the login reject it, or better call
// EncryptFor.
func SignJWT(claims map[string]any) (string, error) {
	key, err := jwtKey()
	if err != nil {
		return "", err
	}
	for k, v := range claims { // drop empty optional claims
		if v == nil || v == "" {
			delete(claims, k)
		}
	}
	payload, err := json.Marshal(claims)
	if err != nil {
		return "", err
	}
	unsigned := jwtHeader + "." + b64.EncodeToString(payload)
	m := hmac.New(sha256.New, key)
	m.Write([]byte(unsigned))
	return unsigned + "." + b64.EncodeToString(m.Sum(nil)), nil
}

// ParseJWT verifies the signature (HS256 only, "none" and other algorithms
// are rejected) and expiration, and returns the claims.
func ParseJWT(token string) (map[string]any, error) {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return nil, errors.New("auth: malformed jwt")
	}
	head, err := b64.DecodeString(parts[0])
	if err != nil {
		return nil, errors.New("auth: malformed jwt")
	}
	var h struct {
		Alg string `json:"alg"`
	}
	if json.Unmarshal(head, &h) != nil || h.Alg != "HS256" {
		return nil, errors.New("auth: unsupported jwt algorithm")
	}
	keys, err := verifyKeys()
	if err != nil {
		return nil, err
	}
	sig, err := b64.DecodeString(parts[2])
	if err != nil {
		return nil, errors.New("auth: invalid jwt signature")
	}
	valid := false
	for _, key := range keys {
		m := hmac.New(sha256.New, key)
		m.Write([]byte(parts[0] + "." + parts[1]))
		valid = valid || subtle.ConstantTimeCompare(sig, m.Sum(nil)) == 1
	}
	if !valid {
		return nil, errors.New("auth: invalid jwt signature")
	}
	body, err := b64.DecodeString(parts[1])
	if err != nil {
		return nil, errors.New("auth: malformed jwt")
	}
	var claims map[string]any
	dec := json.NewDecoder(strings.NewReader(string(body)))
	dec.UseNumber()
	if err := dec.Decode(&claims); err != nil {
		return nil, errors.New("auth: malformed jwt")
	}
	now := time.Now().Unix()
	if exp, ok := num(claims["exp"]); ok && now > exp {
		return nil, errors.New("auth: jwt expired")
	}
	if nbf, ok := num(claims["nbf"]); ok && now < nbf {
		return nil, errors.New("auth: jwt not valid yet")
	}
	return claims, nil
}

// VerifyJWT parses a token issued by IssueToken into an Identity.
func VerifyJWT(token string) (*Identity, error) {
	c, err := ParseJWT(token)
	if err != nil {
		return nil, err
	}
	if use, _ := c["use"].(string); use != "" && use != "access" {
		return nil, errors.New("auth: this jwt is not an access token")
	}
	id := &Identity{}
	if v, ok := num(c["id"]); ok {
		id.ID = v
	} else if s, ok := c["sub"].(string); ok {
		id.ID, _ = strconv.ParseInt(s, 10, 64)
	}
	id.Role, _ = c["role"].(string)
	id.Name, _ = c["name"].(string)
	id.Email, _ = c["email"].(string)
	id.SessionID, _ = c["jti"].(string)
	if perms, ok := c["perms"].([]any); ok {
		for _, p := range perms {
			if s, ok := p.(string); ok {
				id.Permissions = append(id.Permissions, s)
			}
		}
	}
	if data, ok := c["data"].(map[string]any); ok {
		id.Data = data
	}
	id.IssuedAt, _ = num(c["iat"])
	id.ExpiresAt, _ = num(c["exp"])
	return id, nil
}

func num(v any) (int64, bool) {
	switch n := v.(type) {
	case json.Number:
		i, err := n.Int64()
		if err != nil {
			f, ferr := n.Float64()
			return int64(f), ferr == nil
		}
		return i, true
	case float64:
		return int64(n), true
	case int64:
		return n, true
	}
	return 0, false
}
