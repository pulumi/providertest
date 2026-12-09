package plandiff

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"github.com/pulumi/pulumi/sdk/v3/go/common/resource"
	"github.com/pulumi/pulumi/sdk/v3/go/common/resource/archive"
	"github.com/pulumi/pulumi/sdk/v3/go/common/resource/asset"
	"github.com/pulumi/pulumi/sdk/v3/go/common/resource/plugin"
	"github.com/pulumi/pulumi/sdk/v3/go/common/resource/sig"
)

// Matcher matches a PropertyValue in diff assertions.
type Matcher interface {
	Match(v resource.PropertyValue) bool
	Describe() string
}

type matcherFunc struct {
	match    func(resource.PropertyValue) bool
	describe string
}

func (m matcherFunc) Match(v resource.PropertyValue) bool {
	return m.match(v)
}

func (m matcherFunc) Describe() string {
	return m.describe
}

// Any matches any PropertyValue (including null, unknown, or secret).
func Any() Matcher {
	return matcherFunc{
		match:    func(resource.PropertyValue) bool { return true },
		describe: "<any>",
	}
}

// Unknown matches computed/unknown preview values.
func Unknown() Matcher {
	return matcherFunc{
		match:    IsUnknown,
		describe: "[computed]",
	}
}

// Secret matches secret values regardless of their inner value.
func Secret() Matcher {
	return matcherFunc{
		match:    IsSecret,
		describe: "[secret]",
	}
}

// SecretValue matches a secret value whose inner element matches expected.
func SecretValue(expected any) Matcher {
	describe := "[secret (expected value redacted)]"
	if m, ok := expected.(Matcher); ok && m.Describe() == "[computed]" {
		describe = "[secret (computed)]"
	}
	return matcherFunc{
		match: func(v resource.PropertyValue) bool {
			if v.IsSecret() {
				return MatchesValue(v.SecretValue().Element, expected)
			}
			if v.IsOutput() && v.OutputValue().Secret {
				if !v.OutputValue().Known {
					return MatchesValue(unknownPropertyValue(), expected)
				}
				return MatchesValue(v.OutputValue().Element, expected)
			}
			return false
		},
		describe: describe,
	}
}

// IsUnknown reports whether v represents a computed/unknown preview value.
func IsUnknown(v resource.PropertyValue) bool {
	return v.IsComputed() || (v.IsOutput() && !v.OutputValue().Known)
}

// IsSecret reports whether v is a secret value.
func IsSecret(v resource.PropertyValue) bool {
	return v.IsSecret() || (v.IsOutput() && v.OutputValue().Secret)
}

// MatchesValue compares an actual PropertyValue against an expected Go value,
// resource.PropertyValue, or Matcher.
func MatchesValue(actual resource.PropertyValue, expected any) bool {
	if m, ok := expected.(Matcher); ok {
		return m.Match(actual)
	}
	if pv, ok := expected.(resource.PropertyValue); ok {
		return actual.DeepEquals(pv)
	}
	want := goValueToPropertyValue(expected)
	return actual.DeepEquals(want)
}

// FormatValue returns a deterministic, secret-safe string representation of v.
func FormatValue(v resource.PropertyValue) string {
	switch {
	case IsSecret(v):
		return "[secret]"
	case IsUnknown(v):
		return "[computed]"
	case v.IsOutput():
		return FormatValue(v.OutputValue().Element)
	case v.IsNull():
		return "null"
	case v.IsBool():
		return strconv.FormatBool(v.BoolValue())
	case v.IsNumber():
		return strconv.FormatFloat(v.NumberValue(), 'g', -1, 64)
	case v.IsString():
		return strconv.Quote(v.StringValue())
	case v.IsArray():
		arr := v.ArrayValue()
		parts := make([]string, len(arr))
		for i, elem := range arr {
			parts[i] = FormatValue(elem)
		}
		return "[" + strings.Join(parts, ", ") + "]"
	case v.IsObject():
		obj := v.ObjectValue()
		keys := obj.StableKeys()
		parts := make([]string, len(keys))
		for i, k := range keys {
			parts[i] = fmt.Sprintf("%s: %s", k, FormatValue(obj[k]))
		}
		return "{" + strings.Join(parts, ", ") + "}"
	default:
		return v.RedactSecrets()
	}
}

// FormatExpected returns a human-readable string for an expected value or Matcher.
func FormatExpected(expected any) string {
	if m, ok := expected.(Matcher); ok {
		return m.Describe()
	}
	if pv, ok := expected.(resource.PropertyValue); ok {
		return FormatValue(pv)
	}
	return FormatValue(goValueToPropertyValue(expected))
}

func unknownPropertyValue() resource.PropertyValue {
	return resource.NewComputedProperty(resource.Computed{
		Element: resource.NewStringProperty(""),
	})
}

func decodePropertyMap(m map[string]any) resource.PropertyMap {
	out := make(resource.PropertyMap, len(m))
	for k, v := range m {
		out[resource.PropertyKey(k)] = decodePropertyValue(v)
	}
	return out
}

func decodePropertyValue(v any) resource.PropertyValue {
	return resource.NewPropertyValueRepl(v, nil, decodeWireValue)
}

func decodeWireValue(v any) (resource.PropertyValue, bool) {
	if pv, ok := decodeJSONNumber(v); ok {
		return pv, true
	}
	switch val := v.(type) {
	case string:
		if val == plugin.UnknownStringValue {
			return unknownPropertyValue(), true
		}
	case map[string]any:
		if sigVal, ok := val[sig.Key].(string); ok {
			switch sigVal {
			case sig.Secret:
				if plaintext, ok := val["plaintext"].(string); ok {
					return resource.MakeSecret(decodeSecretPlaintext(plaintext)), true
				}
				if inner, hasVal := val["value"]; hasVal {
					return resource.MakeSecret(decodePropertyValue(inner)), true
				}
				return resource.MakeSecret(resource.NewStringProperty("[secret]")), true
			case sig.OutputValue:
				isSecret, _ := val["secret"].(bool)
				elem := unknownPropertyValue()
				if inner, hasVal := val["value"]; hasVal {
					elem = decodePropertyValue(inner)
				}
				if isSecret {
					return resource.MakeSecret(elem), true
				}
				return elem, true
			case sig.AssetSig:
				if a, ok, err := asset.Deserialize(val); err == nil && ok {
					return resource.NewAssetProperty(a), true
				}
			case sig.ArchiveSig:
				if a, ok, err := archive.Deserialize(val); err == nil && ok {
					return resource.NewArchiveProperty(a), true
				}
			case sig.ResourceReference:
				if urnStr, ok := val["urn"].(string); ok {
					urn := resource.URN(urnStr)
					pkgVer, _ := val["packageVersion"].(string)
					ref := resource.ResourceReference{
						URN:            urn,
						PackageVersion: pkgVer,
					}
					if urn.IsValid() {
						ref.Name = urn.Name()
						ref.Type = string(urn.Type())
					}
					if rawID, hasID := val["id"]; hasID {
						ref.ID = decodePropertyValue(rawID)
					}
					return resource.NewResourceReferenceProperty(ref), true
				}
			}
		}
	}
	return resource.PropertyValue{}, false
}

func decodeSecretPlaintext(plaintext string) resource.PropertyValue {
	var decoded any
	if err := json.Unmarshal([]byte(plaintext), &decoded); err == nil {
		return decodePropertyValue(decoded)
	}
	return resource.NewStringProperty(plaintext)
}

func decodeJSONNumber(v any) (resource.PropertyValue, bool) {
	if n, ok := v.(json.Number); ok {
		if f, err := n.Float64(); err == nil {
			return resource.NewNumberProperty(f), true
		}
		return resource.NewStringProperty(n.String()), true
	}
	return resource.PropertyValue{}, false
}

func goValueToPropertyValue(v any) resource.PropertyValue {
	return resource.NewPropertyValueRepl(v, nil, decodeJSONNumber)
}
