package config

import (
	"encoding"
	"encoding/json"
	"fmt"
	"maps"
	"math"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func fingerprintsOf(t *testing.T, cfg *Config) map[string]SectionFingerprint {
	t.Helper()
	got, err := cfg.SectionFingerprints()
	require.NoError(t, err)
	return got
}

// populatedConfig fills every map, slice and pointer below Config, so each has something a
// write through an alias can reach.
func populatedConfig(t *testing.T) *Config {
	t.Helper()
	cfg := &Config{}
	root := reflect.ValueOf(cfg).Elem()
	for i := range root.NumField() {
		if root.Type().Field(i).IsExported() {
			populate(t, root.Field(i))
		}
	}
	return cfg
}

func populate(t *testing.T, v reflect.Value) {
	t.Helper()
	switch v.Kind() {
	case reflect.Struct:
		for i := range v.NumField() {
			populate(t, v.Field(i))
		}
	case reflect.Pointer:
		v.Set(reflect.New(v.Type().Elem()))
		populate(t, v.Elem())
	case reflect.Slice:
		v.Set(reflect.MakeSlice(v.Type(), 1, 1))
		populate(t, v.Index(0))
	case reflect.Map:
		elem := reflect.New(v.Type().Elem()).Elem()
		populate(t, elem)
		v.Set(reflect.MakeMap(v.Type()))
		v.SetMapIndex(reflect.ValueOf("k").Convert(v.Type().Key()), elem)
	default:
		require.Truef(t, changeScalar(v), "populate cannot fill a %s", v.Type())
	}
}

// changeScalar gives a scalar another value and reports whether it knows v's kind.
func changeScalar(v reflect.Value) bool {
	switch {
	case v.Kind() == reflect.String:
		v.SetString(v.String() + "x")
	case v.Kind() == reflect.Bool:
		v.SetBool(!v.Bool())
	case v.CanInt():
		v.SetInt(v.Int() + 1)
	default:
		return false
	}
	return true
}

// forEachScalar calls fn with every scalar reachable from v and its path. A map element is a
// copy, so a write to v takes effect once store puts it back.
func forEachScalar(v reflect.Value, path string, fn func(path string, v reflect.Value, store func())) {
	switch v.Kind() {
	case reflect.Struct:
		for i := range v.NumField() {
			forEachScalar(v.Field(i), path+"."+v.Type().Field(i).Name, fn)
		}
	case reflect.Pointer:
		forEachScalar(v.Elem(), path, fn)
	case reflect.Slice:
		forEachScalar(v.Index(0), path+"[0]", fn)
	case reflect.Map:
		for _, key := range v.MapKeys() {
			elem := reflect.New(v.Type().Elem()).Elem()
			elem.Set(v.MapIndex(key))
			forEachScalar(elem, fmt.Sprintf("%s[%s]", path, key), func(p string, scalar reflect.Value, store func()) {
				fn(p, scalar, func() { store(); v.SetMapIndex(key, elem) })
			})
		}
	default:
		fn(path, v, func() {})
	}
}

// TestSectionFingerprintsSeeEveryField changes each scalar of a fully populated config in turn,
// through its map, slice or pointer, and expects its own section and no other to change.
func TestSectionFingerprintsSeeEveryField(t *testing.T) {
	cfg := populatedConfig(t)
	root := reflect.ValueOf(cfg).Elem()
	before := fingerprintsOf(t, cfg)
	sections := maps.Clone(configSections)
	delete(sections, "observability") // no Config field: read from the loaded tree
	require.Equal(t, slices.Sorted(maps.Keys(sections)), slices.Sorted(maps.Keys(before)), "one per section, keyed by its config key")
	for i := range root.NumField() {
		field := root.Type().Field(i)
		if !field.IsExported() {
			continue
		}
		scalars := 0
		forEachScalar(root.Field(i), field.Name, func(path string, v reflect.Value, store func()) {
			scalars++
			require.True(t, changeScalar(v), path)
			store()
			after := fingerprintsOf(t, cfg)
			for key := range after {
				if key == koanfTagName(&field, "koanf") {
					assert.NotEqual(t, before[key], after[key], "%s must change %s", path, key)
				} else {
					assert.Equal(t, before[key], after[key], "%s must not change %s", path, key)
				}
			}
			before = after
		})
		require.Positive(t, scalars, field.Name)
	}
}

func TestSectionFingerprintsAreStable(t *testing.T) {
	cfg := &Config{KeyStore: KeyStoreConfig{Keys: map[string]KeyPairConfig{}}}
	for i := range 20 {
		cfg.KeyStore.Keys[fmt.Sprintf("k%d", i)] = KeyPairConfig{}
	}
	want := fingerprintsOf(t, cfg)
	for range 20 {
		assert.Equal(t, want, fingerprintsOf(t, cfg))
	}
}

func TestSectionFingerprintsKeepNilApartFromEmpty(t *testing.T) {
	cfg := &Config{}
	before := fingerprintsOf(t, cfg)
	cfg.Databases = map[string]DatabaseConfig{}
	cfg.Auth.JWT.Audience = []string{}
	after := fingerprintsOf(t, cfg)
	assert.NotEqual(t, before["databases"], after["databases"])
	assert.NotEqual(t, before["auth"], after["auth"])
	assert.Equal(t, before["keystore"], after["keystore"])
}

func TestSectionFingerprintsOfANilConfig(t *testing.T) {
	var cfg *Config
	assert.Empty(t, fingerprintsOf(t, cfg))
}

func TestSameSource(t *testing.T) {
	loaded := &Config{src: newConfigSource()}
	copied := *loaded
	var none *Config
	assert.True(t, loaded.SameSource(&copied))
	assert.False(t, loaded.SameSource(&Config{src: newConfigSource()}))
	assert.False(t, loaded.SameSource(&Config{}))
	assert.False(t, loaded.SameSource(nil))
	assert.False(t, none.SameSource(loaded))
	assert.True(t, none.SameSource(nil))
}

func TestFingerprintSectionErrorNamesTheSectionAndNoValue(t *testing.T) {
	_, err := fingerprintSection("server", math.NaN())
	require.EqualError(t, err, `config: section "server" holds a value that cannot be fingerprinted`)
}

var (
	jsonMarshalerType = reflect.TypeFor[json.Marshaler]()
	textMarshalerType = reflect.TypeFor[encoding.TextMarshaler]()
)

// fingerprintGaps returns every place below typ where the JSON encoding could hide a write, or
// make it unstable: a skipped, omitted, unexported, embedded or name-shadowed field, a type that
// encodes itself, and a kind JSON refuses or resolves at run time.
func fingerprintGaps(typ reflect.Type, path string, seen map[reflect.Type]bool) []string {
	if typ.Implements(jsonMarshalerType) || typ.Implements(textMarshalerType) ||
		reflect.PointerTo(typ).Implements(jsonMarshalerType) || reflect.PointerTo(typ).Implements(textMarshalerType) {
		return []string{path + ": encodes itself"}
	}
	switch typ.Kind() {
	case reflect.Pointer, reflect.Slice, reflect.Array:
		return fingerprintGaps(typ.Elem(), path+"[]", seen)
	case reflect.Map:
		if typ.Key().Kind() != reflect.String {
			return []string{path + ": map key is not a string"}
		}
		return fingerprintGaps(typ.Elem(), path+"[]", seen)
	case reflect.Struct:
		if seen[typ] {
			return nil
		}
		seen[typ] = true
		return structFingerprintGaps(typ, path, seen)
	case reflect.Func, reflect.Interface, reflect.Chan, reflect.UnsafePointer, reflect.Uintptr, reflect.Complex64, reflect.Complex128:
		return []string{path + ": " + typ.Kind().String()}
	default:
		return nil
	}
}

func structFingerprintGaps(typ reflect.Type, path string, seen map[reflect.Type]bool) []string {
	var gaps []string
	names := map[string]bool{}
	for i := range typ.NumField() {
		field := typ.Field(i)
		at := path + "." + field.Name
		name, options, _ := strings.Cut(field.Tag.Get("json"), ",")
		if name == "" {
			name = field.Name
		}
		switch {
		case at == "Config.src":
			continue // no exported API writes it, its getters return copies, and SameSource sees it replaced
		case !field.IsExported():
			gaps = append(gaps, at+": unexported")
		case field.Anonymous:
			gaps = append(gaps, at+": embedded")
		case name == "-":
			gaps = append(gaps, at+`: json:"-"`)
		case options != "":
			gaps = append(gaps, at+": json option "+options)
		case names[name]:
			gaps = append(gaps, at+": json name repeated")
		}
		names[name] = true
		gaps = append(gaps, fingerprintGaps(field.Type, at, seen)...)
	}
	return gaps
}

// TestConfigTypeHasNoFingerprintGap fails when a field is added that SectionFingerprints could
// miss. Give the field a plain JSON encoding, or teach the fingerprint about it.
func TestConfigTypeHasNoFingerprintGap(t *testing.T) {
	assert.Empty(t, fingerprintGaps(reflect.TypeFor[Config](), "Config", map[reflect.Type]bool{}))
}

type selfEncoding struct{ hidden string }

func (s *selfEncoding) MarshalJSON() ([]byte, error) { return json.Marshal(len(s.hidden)) }

func TestFingerprintGapsReportsEachHiddenShape(t *testing.T) {
	type embedded struct{ A string }
	type gappy struct {
		Skipped  string            `json:"-"`
		Omitted  string            `json:"omitted,omitempty"`
		Fn       func()            `json:"fn"`
		Any      any               `json:"any"`
		Self     *selfEncoding     `json:"self"`
		ByNumber map[int]string    `json:"bynumber"`
		Nested   map[string][]any  `json:"nested"`
		Fine     map[string]string `json:"fine"`
		embedded
	}
	gaps := fingerprintGaps(reflect.TypeFor[gappy](), "g", map[reflect.Type]bool{})
	assert.Equal(t, []string{
		`g.Skipped: json:"-"`, "g.Omitted: json option omitempty", "g.Fn: func", "g.Any: interface",
		"g.Self: encodes itself", "g.ByNumber: map key is not a string", "g.Nested[][]: interface",
		"g.embedded: unexported",
	}, gaps)

	// Built at run time: go vet refuses the repeated tag in source.
	twins := reflect.StructOf([]reflect.StructField{
		{Name: "A", Type: reflect.TypeFor[string](), Tag: `json:"twin"`},
		{Name: "B", Type: reflect.TypeFor[string](), Tag: `json:"twin"`},
	})
	assert.Equal(t, []string{"t.B: json name repeated"}, fingerprintGaps(twins, "t", map[reflect.Type]bool{}))
}

func BenchmarkSectionFingerprints(b *testing.B) {
	cfg := &Config{Databases: map[string]DatabaseConfig{}}
	for i := range 50 {
		cfg.Databases[fmt.Sprintf("db-%d", i)] = DatabaseConfig{Host: strings.Repeat("h", 64)}
	}
	for b.Loop() {
		if _, err := cfg.SectionFingerprints(); err != nil {
			b.Fatal(err)
		}
	}
}
