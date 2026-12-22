package conformance

import (
	"slices"
	"strings"

	"github.com/pulumi/pulumi/sdk/v3/go/common/resource"
)

// packageSpec is the part of a provider schema that the assertions need.
type packageSpec struct {
	Resources map[string]objectTypeSpec `json:"resources"`
	Types     map[string]objectTypeSpec `json:"types"`
}

type objectTypeSpec struct {
	Properties map[string]propertySpec `json:"properties"`
	Required   []string                `json:"required"`
}

type propertySpec struct {
	Ref                  string        `json:"$ref"`
	Items                *propertySpec `json:"items"`
	AdditionalProperties *propertySpec `json:"additionalProperties"`
}

// isRequiredOutput reports whether the schema requires the output at the path.
func (s packageSpec) isRequiredOutput(resourceType string, path resource.PropertyPath) bool {
	name, ok := path[len(path)-1].(string)
	if !ok {
		return false
	}
	resourceSchema := s.Resources[resourceType]
	if len(path) == 1 {
		return slices.Contains(resourceSchema.Required, name)
	}
	parent, ok := s.findProperty(resourceSchema.Properties, path[:len(path)-1])
	if !ok {
		return false
	}
	parentType, ok := s.objectType(parent.Ref)
	return ok && slices.Contains(parentType.Required, name)
}

// findProperty returns the schema of the property at the path, starting from the given properties.
// It follows arrays, maps, and object types in the same schema.
func (s packageSpec) findProperty(properties map[string]propertySpec, path resource.PropertyPath) (propertySpec, bool) {
	name, ok := path[0].(string)
	if !ok {
		return propertySpec{}, false
	}
	property, ok := properties[name]
	if !ok {
		return propertySpec{}, false
	}
	for rest := path[1:]; len(rest) > 0; rest = rest[1:] {
		switch {
		case property.Items != nil:
			property = *property.Items
		case property.AdditionalProperties != nil:
			property = *property.AdditionalProperties
		default:
			objectType, ok := s.objectType(property.Ref)
			if !ok {
				return propertySpec{}, false
			}
			return s.findProperty(objectType.Properties, rest)
		}
	}
	return property, true
}

// objectType returns the object type that the reference points to.
// A reference to the schema of another package is not followed.
func (s packageSpec) objectType(ref string) (objectTypeSpec, bool) {
	name, ok := strings.CutPrefix(ref, "#/types/")
	if !ok {
		return objectTypeSpec{}, false
	}
	objectType, ok := s.Types[name]
	return objectType, ok
}
