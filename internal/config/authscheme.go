package config

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/textproto"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"gopkg.in/yaml.v3"
)

// AuthScheme names one supported authentication scheme for a source.
type AuthScheme string

const (
	// AuthSchemeBearer sends "Authorization: Bearer TOKEN".
	AuthSchemeBearer AuthScheme = "bearer"
	// AuthSchemeBasic sends "Authorization: Basic BASE64(USER:PASSWORD)".
	AuthSchemeBasic AuthScheme = "basic"
	// AuthSchemeHeader sends a custom header with the token as the full value.
	AuthSchemeHeader AuthScheme = "header"
	// AuthSchemePVEAPIToken sends the Proxmox VE API token header.
	AuthSchemePVEAPIToken AuthScheme = "pve_api_token"
	// AuthSchemePBSAPIToken sends the Proxmox Backup Server API token header.
	AuthSchemePBSAPIToken AuthScheme = "pbs_api_token"
)

const (
	// maxAuthNameRunes bounds a user name or a token identifier.
	maxAuthNameRunes = 256
	// minAuthSecretRunes keeps the exact redaction rule of a secret specific.
	// A shorter rule matches unrelated evidence text.
	minAuthSecretRunes = 8
	// maxAuthSecretRunes bounds one resolved secret value.
	maxAuthSecretRunes = 4096
)

// authSchemeKeys gives the keys that each scheme reads: one optional identity
// key and one secret, which takes the suffix _env or _file.
var authSchemeKeys = map[AuthScheme]struct{ identity, secret string }{
	AuthSchemeBearer:      {"", "token"},
	AuthSchemeBasic:       {"username", "password"},
	AuthSchemeHeader:      {"header", "token"},
	AuthSchemePVEAPIToken: {"token_id", "secret"},
	AuthSchemePBSAPIToken: {"token_id", "secret"},
}

// authTokenIDRe excludes the characters that separate the identifier from the
// secret in the header value. config.schema.json holds the same pattern.
var authTokenIDRe = regexp.MustCompile(`^[^\x00-\x20\x7F-\xA0:=]+@[^\x00-\x20\x7F-\xA0:=@!]+![^\x00-\x20\x7F-\xA0:=@!]+$`)

// SecretRef gives the location of one secret. Exactly one field is set.
type SecretRef struct {
	Env  string
	File string
}

// AuthConfig holds the declarative authentication block of one source.
type AuthConfig struct {
	Scheme AuthScheme
	// Identity is the header name, the basic-auth user name, or the Proxmox
	// token identifier. It is not a secret. The bearer scheme has none.
	Identity string
	// Secret holds the location of the token, password, or token secret.
	Secret SecretRef
}

// parseAuthSource validates the optional auth block of one source. It refuses
// an auth block together with the legacy token fields, a literal secret, and a
// scheme with a missing or unused key.
func parseAuthSource(name string, fs fileSource) (*AuthConfig, ValidationErrors) {
	if fs.Auth.IsZero() {
		return nil, nil
	}
	var errs ValidationErrors
	path := "sources." + name + ".auth"
	fail := func(key, message string) {
		errs = append(errs, ValidationError{path + key, message})
	}
	if fs.TokenEnv != "" || strings.TrimSpace(fs.TokenFile) != "" || fs.TokenHeader != "" {
		errs = append(errs, ValidationError{
			"sources." + name,
			"auth and token_env, token_file, or token_header are mutually exclusive",
		})
	}
	fields, nonScalar, message := authFields(&fs.Auth)
	if message != "" {
		fail("", message)
		return nil, errs
	}
	// A list or a mapping hides an unknown key behind the value type error.
	for _, key := range slices.Sorted(maps.Keys(nonScalar)) {
		switch key {
		case "token", "password", "secret":
			fail("", "literal secrets are not allowed. Use "+key+"_env or "+key+"_file")
			return nil, errs
		}
		if _, knownKey := authBlockKeys()[key]; !knownKey {
			fail("", "contains an unknown key")
			return nil, errs
		}
	}
	if len(nonScalar) > 0 {
		fail("", "each value must be a string")
		return nil, errs
	}
	scheme := AuthScheme(fields["scheme"])
	keys, known := authSchemeKeys[scheme]
	if !known {
		if scheme == "" {
			fail(".scheme", "required")
		} else {
			fail(".scheme", "must be bearer, basic, header, pve_api_token, or pbs_api_token")
		}
		return nil, errs
	}

	envKey, fileKey := keys.secret+"_env", keys.secret+"_file"
	for _, key := range slices.Sorted(maps.Keys(fields)) {
		switch key {
		case "scheme", envKey, fileKey:
		case "token", "password", "secret":
			fail("", "literal secrets are not allowed. Use "+key+"_env or "+key+"_file")
		case "header", "username", "token_id", "token_env", "token_file",
			"password_env", "password_file", "secret_env", "secret_file":
			if key != keys.identity {
				fail("."+key, "is not used by scheme "+string(scheme))
			}
		default:
			// The key can be a misplaced secret, so the message does not repeat it.
			fail("", "contains an unknown key")
		}
	}

	identity := fields[keys.identity]
	if keys.identity != "" {
		if message := checkAuthIdentity(scheme, identity, fs.Headers); message != "" {
			fail("."+keys.identity, message)
		}
	}

	env, hasEnv := fields[envKey]
	file, hasFile := fields[fileKey]
	switch {
	case hasEnv && hasFile:
		fail("", "set only one of "+envKey+" or "+fileKey)
	case hasEnv && !envNameRe.MatchString(env):
		fail("."+envKey, "invalid environment variable name")
	case hasFile && strings.TrimSpace(file) == "":
		fail("."+fileKey, "must not be blank")
	case hasFile && (len([]rune(file)) > 4096 || hasControl(file)):
		fail("."+fileKey, "must be a valid path of at most 4096 characters")
	case !hasEnv && !hasFile:
		fail("", "requires "+envKey+" or "+fileKey)
	}
	if len(errs) > 0 {
		return nil, errs
	}
	return &AuthConfig{
		Scheme:   scheme,
		Identity: identity,
		Secret:   SecretRef{Env: env, File: strings.TrimSpace(file)},
	}, nil
}

// authFields reads the block as string values and keeps the difference between
// an absent key and an empty key. A null block is an error: without it, a block
// with no content gives a source that sends no credential. The message never
// repeats a value, because the value can be a misplaced secret.
func authFields(node *yaml.Node) (map[string]string, map[string]struct{}, string) {
	var raw map[string]yaml.Node
	if err := node.Decode(&raw); err != nil || raw == nil {
		return nil, nil, "must be a mapping with unique keys"
	}
	fields := make(map[string]string, len(raw))
	var nonScalar map[string]struct{}
	for key, value := range raw {
		if value.Kind == yaml.AliasNode {
			value = *value.Alias
		}
		if value.Kind != yaml.ScalarNode || value.ShortTag() != "!!str" {
			if nonScalar == nil {
				nonScalar = make(map[string]struct{})
			}
			nonScalar[key] = struct{}{}
			continue
		}
		fields[key] = value.Value
	}
	return fields, nonScalar, ""
}

// authBlockKeys gives every key that the auth block reads. The list comes from
// the scheme table, so a new scheme needs no second list.
func authBlockKeys() map[string]struct{} {
	keys := map[string]struct{}{"scheme": {}, "header": {}, "username": {}, "token_id": {}}
	for _, scheme := range authSchemeKeys {
		if scheme.identity != "" {
			keys[scheme.identity] = struct{}{}
		}
		keys[scheme.secret+"_env"] = struct{}{}
		keys[scheme.secret+"_file"] = struct{}{}
	}
	return keys
}

// checkAuthIdentity gives an empty string for a usable identity value.
func checkAuthIdentity(scheme AuthScheme, value string, static map[string]string) string {
	switch {
	case value == "":
		return "required for scheme " + string(scheme)
	case scheme == AuthSchemeHeader:
		if !headerNameRe.MatchString(value) {
			return "invalid header name"
		}
		if isReservedHeaderName(value) {
			return "reserved header name"
		}
		for name := range static {
			if strings.EqualFold(name, value) {
				return "conflicts with a static header"
			}
		}
	case len([]rune(value)) > maxAuthNameRunes:
		return "must be <= 256 characters"
	case scheme == AuthSchemeBasic:
		if strings.Contains(value, ":") {
			return "must not contain a colon"
		}
		if hasControl(value) {
			return "must not contain control characters"
		}
	case !authTokenIDRe.MatchString(value):
		return "must have the form user@realm!tokenname without spaces, colons, or equals signs"
	}
	return ""
}

// SourceAuth resolves the authentication of one source. It gives the request
// headers and every secret part and derived form for redaction. It does not
// send a request, so invalid credentials fail at startup.
func SourceAuth(src Source) (map[string]string, []string, error) {
	if src.Auth == nil {
		token, err := ResolveToken(src)
		if err != nil {
			return nil, nil, err
		}
		headers := AuthHeaders(src, token)
		if token == "" {
			return headers, nil, nil
		}
		return headers, withEscapedForms(legacyTokenForms(token)), nil
	}
	name, value, secrets, err := src.Auth.material()
	if err != nil {
		return nil, nil, err
	}
	headers := AuthHeaders(src, "")
	headers[name] = value
	return headers, secrets, nil
}

// material builds the header name, the header value, and the redaction forms of
// an auth block that parseAuthSource accepted.
func (a *AuthConfig) material() (string, string, []string, error) {
	secret, err := a.resolveSecret()
	if err != nil {
		return "", "", nil, err
	}
	forms := []string{secret}
	name, value := "Authorization", ""
	switch a.Scheme {
	case AuthSchemeBearer:
		value = "Bearer " + secret
	case AuthSchemeBasic:
		pair := a.Identity + ":" + secret
		encoded := base64.StdEncoding.EncodeToString([]byte(pair))
		value = "Basic " + encoded
		forms = append(forms, pair, encoded,
			base64.RawStdEncoding.EncodeToString([]byte(pair)),
			base64.URLEncoding.EncodeToString([]byte(pair)),
			base64.RawURLEncoding.EncodeToString([]byte(pair)))
	case AuthSchemeHeader:
		name, value = textproto.CanonicalMIMEHeaderKey(a.Identity), secret
	case AuthSchemePVEAPIToken:
		joined := a.Identity + "=" + secret
		value = "PVEAPIToken=" + joined
		forms = append(forms, joined)
	case AuthSchemePBSAPIToken:
		joined := a.Identity + ":" + secret
		value = "PBSAPIToken " + joined
		forms = append(forms, joined)
	default:
		return "", "", nil, errors.New("unsupported auth scheme")
	}
	return name, value, withEscapedForms(append(forms, value)), nil
}

// withEscapedForms adds the URL-escaped and the JSON-escaped form of each value.
// A log line often holds a request in one of these forms.
func withEscapedForms(values []string) []string {
	var out []string
	for _, value := range values {
		forms := []string{value, url.QueryEscape(value), url.PathEscape(value), strings.Trim(strconv.Quote(value), `"`)}
		if escaped, err := json.Marshal(value); err == nil {
			forms = append(forms, string(escaped[1:len(escaped)-1]))
		}
		for _, form := range forms {
			// An empty rule would match unrelated evidence text.
			if form == "" || slices.Contains(out, form) {
				continue
			}
			out = append(out, form)
		}
	}
	return out
}

// resolveSecret reads the secret and refuses a value that cannot go into a
// request header or a specific redaction rule. The error never contains the
// value.
func (a *AuthConfig) resolveSecret() (string, error) {
	field := authSchemeKeys[a.Scheme].secret
	var value, refKey string
	if a.Secret.File != "" {
		refKey = field + "_file"
		var err error
		if value, err = readSecretFile(a.Secret.File); err != nil {
			return "", fmt.Errorf("%s: %w", refKey, err)
		}
	} else {
		refKey = field + "_env"
		if value = strings.TrimSpace(os.Getenv(a.Secret.Env)); value == "" {
			return "", fmt.Errorf("%s: environment variable %s is empty", refKey, a.Secret.Env)
		}
	}
	if isTemplatePlaceholder(value) {
		return "", fmt.Errorf("%s: value is a template placeholder", refKey)
	}
	runes := len([]rune(value))
	switch {
	case runes < minAuthSecretRunes:
		return "", fmt.Errorf("%s value must have at least %d characters", field, minAuthSecretRunes)
	case runes > maxAuthSecretRunes:
		return "", fmt.Errorf("%s value must be <= %d characters", field, maxAuthSecretRunes)
	case hasControl(value):
		return "", fmt.Errorf("%s value must not contain control characters", field)
	case a.Scheme != AuthSchemeBasic && strings.IndexFunc(value, unicode.IsSpace) >= 0:
		return "", fmt.Errorf("%s value must not contain spaces", field)
	}
	return value, nil
}

// legacyTokenForms gives the redaction forms of a legacy token value.
// A value with a Bearer or Basic prefix also registers the bare value.
func legacyTokenForms(token string) []string {
	forms := []string{token}
	if scheme, value, ok := strings.Cut(token, " "); ok &&
		(strings.EqualFold(scheme, "bearer") || strings.EqualFold(scheme, "basic")) {
		if bare := strings.TrimSpace(value); bare != "" {
			forms = append(forms, bare)
		}
	}
	return forms
}
