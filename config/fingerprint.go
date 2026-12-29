package config

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"reflect"
)

// SectionFingerprint identifies the content of one config section at one moment. Equal
// fingerprints mean equal content. It is an unkeyed digest of a section that may hold secrets, so
// a guessed value can be checked against it: compare fingerprints, never log or store one.
type SectionFingerprint [sha256.Size]byte

// SectionFingerprints returns one fingerprint per top-level section, keyed by the section's
// config key (`keystore`, `messaging`, …), so two calls tell which sections changed between
// them, through a map entry, slice element or pointer included. It is the SHA-256 of the
// section's JSON encoding, which sorts map keys and keeps nil apart from empty. The loaded
// koanf tree behind the getters is not covered, nor is the observability section, which lives
// only there: no exported API writes that tree, and SameSource tells whether it was replaced. Two
// strings that differ only in invalid UTF-8 bytes share an encoding.
//
// A nil Config has no sections. The error, for a value JSON cannot encode, names the section and
// never the value. The caller must not write the Config concurrently.
func (c *Config) SectionFingerprints() (map[string]SectionFingerprint, error) {
	if c == nil {
		return nil, nil
	}
	root := reflect.ValueOf(c).Elem()
	fingerprints := make(map[string]SectionFingerprint, root.NumField())
	for i := range root.NumField() {
		field := root.Type().Field(i)
		if !field.IsExported() {
			continue
		}
		key := field.Tag.Get("koanf")
		fingerprint, err := fingerprintSection(key, root.Field(i).Addr().Interface())
		if err != nil {
			return nil, err
		}
		fingerprints[key] = fingerprint
	}
	return fingerprints, nil
}

// SameSource reports whether c and other read the same loaded configuration through their getters
// and InjectInto. A copy of a Config shares its source; a Config built as a literal has none, so
// assigning one over a loaded Config loses every key outside the typed sections.
func (c *Config) SameSource(other *Config) bool {
	if c == nil || other == nil {
		return c == other
	}
	return c.src == other.src
}

// fingerprintSection drops the encoder's error, which quotes the value it refused.
func fingerprintSection(key string, section any) (SectionFingerprint, error) {
	encoded, err := json.Marshal(section)
	if err != nil {
		return SectionFingerprint{}, fmt.Errorf("config: section %q holds a value that cannot be fingerprinted", key)
	}
	return sha256.Sum256(encoded), nil
}
