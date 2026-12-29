package config

import (
	"net/url"
	"slices"
	"strings"
)

// pgSSLEnvKey pairs a libpq PGSSL* environment variable with its DSN keyword.
// pgx's parseEnvSettings maps these six, skipping an empty value except PGSSLCERTMODE's,
// and mergeSettings copies DSN over env, so a present DSN key — empty included — shadows
// the variable.
type pgSSLEnvKey struct {
	env string
	dsn string
}

const (
	pgDSNSSLMode        = "sslmode"
	pgDSNSSLRootCert    = "sslrootcert"
	pgDSNSSLCert        = "sslcert"
	pgDSNSSLKey         = "sslkey"
	pgDSNSSLNegotiation = "sslnegotiation"
	// pgDSNSSLCertMode governs only whether pgx sends a client certificate; it never claims TLS.
	pgDSNSSLCertMode = "sslcertmode"
	// pgDSNSSLAlias is the URI-only spelling pgx rewrites into sslmode=require.
	pgDSNSSLAlias = "ssl"
	pgDSNService  = "service"
)

// pgSSLEnvKeys is the production table of judged PGSSL* env names: the five TLS-claim keys
// and sslcertmode. Hermetic test helpers reuse it so a newly judged variable cannot slip
// past the scrub.
var pgSSLEnvKeys = []pgSSLEnvKey{
	{env: "PGSSLMODE", dsn: pgDSNSSLMode},
	{env: pgEnvSSLRootCert, dsn: pgDSNSSLRootCert},
	{env: pgEnvSSLCert, dsn: pgDSNSSLCert},
	{env: pgEnvSSLKey, dsn: pgDSNSSLKey},
	{env: "PGSSLNEGOTIATION", dsn: pgDSNSSLNegotiation},
	{env: pgEnvSSLCertMode, dsn: pgDSNSSLCertMode},
}

const (
	pgEnvService     = "PGSERVICE"
	pgEnvSSLRootCert = "PGSSLROOTCERT"
	pgEnvSSLCert     = "PGSSLCERT"
	pgEnvSSLKey      = "PGSSLKEY"
	// pgSSLRootCertSystem is the sslrootcert sentinel pgx answers with verify-full over any sslmode.
	pgSSLRootCertSystem = "system"
	// pgEnvSSLCertMode is the one PGSSL* variable pgx keeps when set but empty, to reject it.
	pgEnvSSLCertMode = "PGSSLCERTMODE"
)

// pgDSNSetting is one DSN key's presence and value; set includes an empty value, which shadows env.
type pgDSNSetting struct {
	set   bool
	value string
}

// pgDSNTLSKeys is the TLS keys scanPostgresDSN records presence for, parallel to pgSSLEnvKeys.
type pgDSNTLSKeys struct {
	sslmode        pgDSNSetting
	sslrootcert    pgDSNSetting
	sslcert        pgDSNSetting
	sslkey         pgDSNSetting
	sslnegotiation pgDSNSetting
	sslcertmode    pgDSNSetting
}

// pgDSNScan is a connection string's own host, service and TLS-key presence; hostSet includes an empty host, which shadows PGHOST.
type pgDSNScan struct {
	hostSet bool
	host    string
	service pgDSNSetting
	tls     pgDSNTLSKeys
	// sslAliasOwnsClaim records that the ssl=true rewrite, and not an sslmode the URI
	// spelled itself, is what makes the effective sslmode claim TLS.
	sslAliasOwnsClaim bool
}

// claimSource is the key the DSN TEXT carries for a merged TLS key, so the refusal names
// something the operator can find in the string: a sslmode written by the URI ssl=true
// alias is reported as ssl, while an sslmode the URI claims TLS with keeps its own
// spelling even when the alias later overwrote its value.
func (s *pgDSNScan) claimSource(dsnKey string) string {
	if dsnKey == pgDSNSSLMode && s.sslAliasOwnsClaim {
		return pgDSNSSLAlias
	}
	return dsnKey
}

// over merges env under s with pgx's precedence; fromEnv reports that the DSN names no such key.
func (s pgDSNSetting) over(env string) (value string, fromEnv bool) {
	if s.set {
		return s.value, false
	}
	return env, true
}

func pgDSNSettingOf(settings map[string]string, key string) pgDSNSetting {
	value, set := settings[key]
	return pgDSNSetting{set: set, value: value}
}

func pgDSNTLSKeysFrom(settings map[string]string) pgDSNTLSKeys {
	return pgDSNTLSKeys{
		sslmode:        pgDSNSettingOf(settings, pgDSNSSLMode),
		sslrootcert:    pgDSNSettingOf(settings, pgDSNSSLRootCert),
		sslcert:        pgDSNSettingOf(settings, pgDSNSSLCert),
		sslkey:         pgDSNSettingOf(settings, pgDSNSSLKey),
		sslnegotiation: pgDSNSettingOf(settings, pgDSNSSLNegotiation),
		sslcertmode:    pgDSNSettingOf(settings, pgDSNSSLCertMode),
	}
}

func (t *pgDSNTLSKeys) setting(dsn string) pgDSNSetting {
	switch dsn {
	case pgDSNSSLMode:
		return t.sslmode
	case pgDSNSSLRootCert:
		return t.sslrootcert
	case pgDSNSSLCert:
		return t.sslcert
	case pgDSNSSLKey:
		return t.sslkey
	case pgDSNSSLNegotiation:
		return t.sslnegotiation
	case pgDSNSSLCertMode:
		return t.sslcertmode
	default:
		return pgDSNSetting{}
	}
}

// pgTLSKeyClaims is the unchanged [C65.2] rule 2 claim test, applied to one merged key.
func pgTLSKeyClaims(dsnKey, value string) bool {
	if dsnKey == pgDSNSSLCertMode {
		return false
	}
	switch dsnKey {
	case pgDSNSSLMode:
		return slices.Contains(pgTLSMandatorySSLModes, value)
	case pgDSNSSLNegotiation:
		return value == "direct"
	default:
		return value != ""
	}
}

// dsnClaimsTLS is the DSN-text claim, with no environment: scanner tests stay hermetic.
func (s *pgDSNScan) dsnClaimsTLS() bool {
	for _, k := range pgSSLEnvKeys {
		st := s.tls.setting(k.dsn)
		if st.set && pgTLSKeyClaims(k.dsn, st.value) {
			return true
		}
	}
	return false
}

// scanPostgresDSN mirrors pgx v5 pgconn ParseConfig's tokenizers, without its file and environment reads.
func scanPostgresDSN(cs string) (pgDSNScan, bool) {
	if strings.Contains(cs, "\x00") {
		return pgDSNScan{}, false
	}
	var settings map[string]string
	var aliasOwnsClaim, ok bool
	if body, isURI := pgURIBody(cs); isURI {
		settings, aliasOwnsClaim, ok = pgURISettings(body)
	} else {
		settings, ok = pgKeywordSettings(cs)
	}
	if !ok {
		return pgDSNScan{}, false
	}
	host, hostSet := settings["host"]
	return pgDSNScan{
		hostSet:           hostSet,
		host:              host,
		service:           pgDSNSettingOf(settings, pgDSNService),
		tls:               pgDSNTLSKeysFrom(settings),
		sslAliasOwnsClaim: aliasOwnsClaim,
	}, true
}

// pgURIBody mirrors pgx v5 ParseConfigWithOptions' exact, case-sensitive URI prefix test.
func pgURIBody(cs string) (string, bool) {
	if body, ok := strings.CutPrefix(cs, "postgresql://"); ok {
		return body, true
	}
	return strings.CutPrefix(cs, "postgres://")
}

// pgURISettings mirrors pgx v5 pgconn parseURLSettings for the host and query settings.
func pgURISettings(p string) (settings map[string]string, aliasOwnsClaim, ok bool) {
	settings = make(map[string]string)
	if i := strings.IndexAny(p, "@/"); i >= 0 && p[i] == '@' {
		p = p[i+1:]
	}
	hosts, p, ok := pgURIHosts(p)
	if !ok {
		return nil, false, false
	}
	if hosts != "" {
		host, decoded := pgURIDecode(hosts)
		if !decoded {
			return nil, false, false
		}
		settings["host"] = host
	}
	if i := strings.IndexByte(p, '?'); i >= 0 {
		aliasOwnsClaim, ok = pgURIQuery(p[i+1:], settings)
		return settings, aliasOwnsClaim, ok
	}
	return settings, false, true
}

// pgURIHosts returns the raw comma-joined host list of a URI authority and the unread rest.
func pgURIHosts(p string) (hosts, rest string, ok bool) {
	var b strings.Builder
	for {
		if strings.HasPrefix(p, "[") {
			end := strings.IndexByte(p, ']')
			if end <= 1 {
				return "", "", false
			}
			b.WriteString(p[1:end])
			p = p[end+1:]
			if pgIndexAnyOrLen(p, ":/?,") != 0 {
				return "", "", false
			}
		} else {
			i := pgIndexAnyOrLen(p, ":/?,")
			b.WriteString(p[:i])
			p = p[i:]
		}
		if strings.HasPrefix(p, ":") {
			p = p[pgIndexAnyOrLen(p, "/?,"):]
		}
		if !strings.HasPrefix(p, ",") {
			return b.String(), p, true
		}
		p = p[1:]
		b.WriteByte(',')
	}
}

// pgIndexAnyOrLen is strings.IndexAny with "not found" meaning the whole string.
func pgIndexAnyOrLen(s, chars string) int {
	if i := strings.IndexAny(s, chars); i >= 0 {
		return i
	}
	return len(s)
}

// pgURIQuery reads a URI's query pairs as pgx v5 pgconn parseURLQueryParams does, as far as
// this scan judges: last occurrence wins, and ssl=true writes sslmode=require when it is the
// later of the two spellings. aliasOwnsClaim reports that the rewrite, not an sslmode the URI
// spelled itself, is what claims TLS — pgx keeps the same provenance in its parseURLMeta.
// pgx additionally deletes the ssl key, which nothing here reads.
func pgURIQuery(params string, settings map[string]string) (aliasOwnsClaim, ok bool) {
	sslWasLast := false
	for params != "" {
		var pair string
		pair, params, _ = strings.Cut(params, "&")
		rawKey, rawValue, found := strings.Cut(pair, "=")
		if !found || strings.Contains(rawValue, "=") {
			return false, false
		}
		key, keyOK := pgURIDecode(rawKey)
		value, valueOK := pgURIDecode(rawValue)
		if !keyOK || !valueOK {
			return false, false
		}
		switch key {
		case pgDSNSSLAlias:
			sslWasLast = true
		case pgDSNSSLMode:
			sslWasLast = false
		}
		settings[key] = value
	}
	if sslWasLast && settings[pgDSNSSLAlias] == "true" {
		written := settings[pgDSNSSLMode]
		settings[pgDSNSSLMode] = sslModeRequire
		return !pgTLSKeyClaims(pgDSNSSLMode, written), true
	}
	return false, true
}

// pgURIDecode mirrors pgx v5 pgconn uriDecode.
func pgURIDecode(raw string) (string, bool) {
	raw = strings.Trim(raw, " ")
	decoded, err := url.PathUnescape(raw)
	return decoded, err == nil && !strings.Contains(raw, " ") && !strings.Contains(decoded, "\x00")
}

const pgKeywordSpace = " \t\n\r\v\f"

// pgKeywordSettings mirrors pgx v5 pgconn parseKeywordValueSettings.
func pgKeywordSettings(s string) (map[string]string, bool) {
	settings := make(map[string]string)
	s = strings.TrimLeft(s, pgKeywordSpace)
	for s != "" {
		key, rest, found := strings.Cut(s, "=")
		key = strings.Trim(key, pgKeywordSpace)
		if !found || key == "" || strings.ContainsAny(key, pgKeywordSpace) {
			return nil, false
		}
		val, rest, ok := pgKeywordValue(strings.TrimLeft(rest, pgKeywordSpace))
		if !ok {
			return nil, false
		}
		settings[key] = val
		s = strings.TrimLeft(rest, pgKeywordSpace)
	}
	return settings, true
}

// pgKeywordValue reads one value, quoted or not, and returns it unescaped with the unread rest.
func pgKeywordValue(s string) (val, rest string, ok bool) {
	quoted := strings.HasPrefix(s, "'")
	if quoted {
		s = s[1:]
	}
	var sb strings.Builder
	for i := 0; i < len(s); i++ {
		switch c := s[i]; {
		case quoted && c == '\'':
			return sb.String(), s[i+1:], true
		case !quoted && strings.IndexByte(pgKeywordSpace, c) >= 0:
			return sb.String(), s[i:], true
		case c == '\\':
			i++
		}
		if i < len(s) {
			sb.WriteByte(s[i])
		}
	}
	return sb.String(), "", !quoted
}
