// Copyright 2025, Pulumi Corporation.
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package pulumi

import (
	"encoding/json"

	"github.com/pulumi/pulumi/sdk/v3/go/common/resource"
	"github.com/pulumi/pulumi/sdk/v3/go/common/resource/archive"
	"github.com/pulumi/pulumi/sdk/v3/go/common/resource/asset"
	"github.com/pulumi/pulumi/sdk/v3/go/common/resource/plugin"
	"github.com/pulumi/pulumi/sdk/v3/go/common/resource/sig"
)

// UnknownPropertyValue returns a computed PropertyValue representing an unknown engine value.
func UnknownPropertyValue() resource.PropertyValue {
	return resource.NewComputedProperty(resource.Computed{
		Element: resource.NewStringProperty(""),
	})
}

// DecodePropertyMap decodes an engine-event property map (including wire secrets,
// outputs, assets, archives, resource references, and computed unknowns) into a PropertyMap.
func DecodePropertyMap(m map[string]any) resource.PropertyMap {
	out := make(resource.PropertyMap, len(m))
	for k, v := range m {
		out[resource.PropertyKey(k)] = DecodePropertyValue(v)
	}
	return out
}

// DecodePropertyValue decodes a single engine-event wire value into a PropertyValue.
func DecodePropertyValue(v any) resource.PropertyValue {
	return resource.NewPropertyValueRepl(v, nil, decodeWireValue)
}

func decodeWireValue(v any) (resource.PropertyValue, bool) {
	if pv, ok := decodeJSONNumber(v); ok {
		return pv, true
	}
	switch val := v.(type) {
	case string:
		if val == plugin.UnknownStringValue {
			return UnknownPropertyValue(), true
		}
	case map[string]any:
		if sigVal, ok := val[sig.Key].(string); ok {
			switch sigVal {
			case sig.Secret:
				if plaintext, ok := val["plaintext"].(string); ok {
					return resource.MakeSecret(decodeSecretPlaintext(plaintext)), true
				}
				if inner, hasVal := val["value"]; hasVal {
					return resource.MakeSecret(DecodePropertyValue(inner)), true
				}
				return resource.MakeSecret(resource.NewStringProperty("[secret]")), true
			case sig.OutputValue:
				isSecret, _ := val["secret"].(bool)
				elem := UnknownPropertyValue()
				if inner, hasVal := val["value"]; hasVal {
					elem = DecodePropertyValue(inner)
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
						ref.ID = DecodePropertyValue(rawID)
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
		return DecodePropertyValue(decoded)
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
