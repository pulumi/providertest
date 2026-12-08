package plandiff

import (
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/pulumi/pulumi/sdk/v3/go/common/resource"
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
		describe: fmt.Sprintf("secret(%s)", FormatExpected(expected)),
	}
}

// IsUnknown reports whether v represents a computed/unknown preview value.
func IsUnknown(v resource.PropertyValue) bool {
	if v.IsComputed() {
		return true
	}
	if v.IsOutput() && !v.OutputValue().Known {
		return true
	}
	return false
}

// IsSecret reports whether v is a secret value.
func IsSecret(v resource.PropertyValue) bool {
	if v.IsSecret() {
		return true
	}
	if v.IsOutput() && v.OutputValue().Secret {
		return true
	}
	return false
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
	switch val := v.(type) {
	case nil:
		return resource.NewNullProperty()
	case bool:
		return resource.NewBoolProperty(val)
	case float64:
		return resource.NewNumberProperty(val)
	case float32:
		return resource.NewNumberProperty(float64(val))
	case int:
		return resource.NewNumberProperty(float64(val))
	case int64:
		return resource.NewNumberProperty(float64(val))
	case uint:
		return resource.NewNumberProperty(float64(val))
	case uint64:
		return resource.NewNumberProperty(float64(val))
	case json.Number:
		if f, err := val.Float64(); err == nil {
			return resource.NewNumberProperty(f)
		}
		return resource.NewStringProperty(val.String())
	case string:
		if val == plugin.UnknownStringValue {
			return unknownPropertyValue()
		}
		return resource.NewStringProperty(val)
	case []any:
		elems := make([]resource.PropertyValue, len(val))
		for i, elem := range val {
			elems[i] = decodePropertyValue(elem)
		}
		return resource.NewArrayProperty(elems)
	case map[string]any:
		if sigVal, ok := val[sig.Key].(string); ok {
			switch sigVal {
			case sig.Secret:
				if plaintext, ok := val["plaintext"].(string); ok {
					return resource.MakeSecret(resource.NewStringProperty(plaintext))
				}
				if inner, hasVal := val["value"]; hasVal {
					return resource.MakeSecret(decodePropertyValue(inner))
				}
				return resource.MakeSecret(resource.NewStringProperty("[secret]"))
			case sig.OutputValue:
				isSecret, _ := val["secret"].(bool)
				var elem resource.PropertyValue
				if inner, hasVal := val["value"]; hasVal {
					elem = decodePropertyValue(inner)
				} else {
					elem = unknownPropertyValue()
				}
				if isSecret {
					return resource.MakeSecret(elem)
				}
				return elem
			default:
				return resource.NewObjectProperty(decodePropertyMap(val))
			}
		}
		return resource.NewObjectProperty(decodePropertyMap(val))
	default:
		return resource.NewPropertyValue(val)
	}
}

func goValueToPropertyValue(v any) resource.PropertyValue {
	switch val := v.(type) {
	case nil:
		return resource.NewNullProperty()
	case resource.PropertyValue:
		return val
	case bool:
		return resource.NewBoolProperty(val)
	case string:
		return resource.NewStringProperty(val)
	case float64:
		return resource.NewNumberProperty(val)
	case float32:
		return resource.NewNumberProperty(float64(val))
	case int:
		return resource.NewNumberProperty(float64(val))
	case int8:
		return resource.NewNumberProperty(float64(val))
	case int16:
		return resource.NewNumberProperty(float64(val))
	case int32:
		return resource.NewNumberProperty(float64(val))
	case int64:
		return resource.NewNumberProperty(float64(val))
	case uint:
		return resource.NewNumberProperty(float64(val))
	case uint8:
		return resource.NewNumberProperty(float64(val))
	case uint16:
		return resource.NewNumberProperty(float64(val))
	case uint32:
		return resource.NewNumberProperty(float64(val))
	case uint64:
		return resource.NewNumberProperty(float64(val))
	case json.Number:
		if f, err := val.Float64(); err == nil {
			return resource.NewNumberProperty(f)
		}
		return resource.NewStringProperty(val.String())
	case []string:
		elems := make([]resource.PropertyValue, len(val))
		for i, s := range val {
			elems[i] = resource.NewStringProperty(s)
		}
		return resource.NewArrayProperty(elems)
	case []resource.PropertyValue:
		elems := make([]resource.PropertyValue, len(val))
		copy(elems, val)
		return resource.NewArrayProperty(elems)
	case []any:
		elems := make([]resource.PropertyValue, len(val))
		for i, elem := range val {
			elems[i] = goValueToPropertyValue(elem)
		}
		return resource.NewArrayProperty(elems)
	case map[string]string:
		keys := make([]string, 0, len(val))
		for k := range val {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		pm := make(resource.PropertyMap, len(val))
		for _, k := range keys {
			pm[resource.PropertyKey(k)] = resource.NewStringProperty(val[k])
		}
		return resource.NewObjectProperty(pm)
	case map[string]any:
		pm := make(resource.PropertyMap, len(val))
		for k, elem := range val {
			pm[resource.PropertyKey(k)] = goValueToPropertyValue(elem)
		}
		return resource.NewObjectProperty(pm)
	case resource.PropertyMap:
		return resource.NewObjectProperty(val)
	default:
		return resource.NewPropertyValue(val)
	}
}
