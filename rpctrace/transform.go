package rpctrace

import (
	"bytes"
	"encoding/json"
	"fmt"

	"github.com/pulumi/pulumi/sdk/v3/go/property"
)

// ReplaceRequest replaces an existing path in the recorded replay request.
func ReplaceRequest(path string, value any) EntryTransform {
	return func(entry Entry) (Entry, error) {
		request, err := setJSONPath(entry.Request, path, value, false)
		if err != nil {
			return Entry{}, fmt.Errorf("replace request path %q: %w", path, err)
		}
		entry.Request = request
		return entry, nil
	}
}

// ReplaceResponse replaces an existing path in the recorded replay expectation.
func ReplaceResponse(path string, value any) EntryTransform {
	return func(entry Entry) (Entry, error) {
		response, err := setJSONPath(entry.Response, path, value, false)
		if err != nil {
			return Entry{}, fmt.Errorf("replace response path %q: %w", path, err)
		}
		entry.Response = response
		return entry, nil
	}
}

// SetRequest sets a path in the recorded replay request. Parent objects and
// arrays must exist, but the final object key may be new.
func SetRequest(path string, value any) EntryTransform {
	return func(entry Entry) (Entry, error) {
		request, err := setJSONPath(entry.Request, path, value, true)
		if err != nil {
			return Entry{}, fmt.Errorf("set request path %q: %w", path, err)
		}
		entry.Request = request
		return entry, nil
	}
}

// SetResponse sets a path in the recorded replay expectation. Parent objects
// and arrays must exist, but the final object key may be new.
func SetResponse(path string, value any) EntryTransform {
	return func(entry Entry) (Entry, error) {
		response, err := setJSONPath(entry.Response, path, value, true)
		if err != nil {
			return Entry{}, fmt.Errorf("set response path %q: %w", path, err)
		}
		entry.Response = response
		return entry, nil
	}
}

// RemoveRequest removes an existing path from the recorded replay request.
func RemoveRequest(path string) EntryTransform {
	return func(entry Entry) (Entry, error) {
		request, err := removeJSONPath(entry.Request, path)
		if err != nil {
			return Entry{}, fmt.Errorf("remove request path %q: %w", path, err)
		}
		entry.Request = request
		return entry, nil
	}
}

// RemoveResponse removes an existing path from the recorded replay expectation.
func RemoveResponse(path string) EntryTransform {
	return func(entry Entry) (Entry, error) {
		response, err := removeJSONPath(entry.Response, path)
		if err != nil {
			return Entry{}, fmt.Errorf("remove response path %q: %w", path, err)
		}
		entry.Response = response
		return entry, nil
	}
}

// WildcardResponse replaces an existing response path with the replay wildcard.
func WildcardResponse(path string) EntryTransform {
	return ReplaceResponse(path, "*")
}

func setJSONPath(doc json.RawMessage, path string, value any, allowMissingFinalKey bool) (json.RawMessage, error) {
	replacement, err := toJSONValue(value)
	if err != nil {
		return nil, err
	}
	if path == "" {
		return marshalJSONValue(replacement)
	}
	if len(doc) == 0 {
		return nil, fmt.Errorf("empty document")
	}
	root, err := decodeJSONValue(doc)
	if err != nil {
		return nil, err
	}
	parsed, err := parsePath(path)
	if err != nil {
		return nil, err
	}
	segments := collectPathSegments(parsed)
	if len(segments) == 0 {
		return nil, fmt.Errorf("empty path")
	}
	if err := setPath(root, segments, replacement, allowMissingFinalKey); err != nil {
		return nil, err
	}
	return marshalJSONValue(root)
}

func removeJSONPath(doc json.RawMessage, path string) (json.RawMessage, error) {
	if path == "" {
		return nil, fmt.Errorf("empty path")
	}
	if len(doc) == 0 {
		return nil, fmt.Errorf("empty document")
	}
	root, err := decodeJSONValue(doc)
	if err != nil {
		return nil, err
	}
	parsed, err := parsePath(path)
	if err != nil {
		return nil, err
	}
	segments := collectPathSegments(parsed)
	if len(segments) == 0 {
		return nil, fmt.Errorf("empty path")
	}
	if err := removePath(root, segments); err != nil {
		return nil, err
	}
	return marshalJSONValue(root)
}

func toJSONValue(value any) (any, error) {
	bytes, err := json.Marshal(value)
	if err != nil {
		return nil, err
	}
	return decodeJSONValue(bytes)
}

func decodeJSONValue(data []byte) (any, error) {
	var value any
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	if err := decoder.Decode(&value); err != nil {
		return nil, err
	}
	return value, nil
}

func marshalJSONValue(value any) (json.RawMessage, error) {
	bytes, err := json.Marshal(value)
	if err != nil {
		return nil, err
	}
	return json.RawMessage(bytes), nil
}

func collectPathSegments(path property.Path) []property.PathSegment {
	var segments []property.PathSegment
	path.Segments(func(segment property.PathSegment) bool {
		segments = append(segments, segment)
		return true
	})
	return segments
}

func setPath(root any, segments []property.PathSegment, value any, allowMissingFinalKey bool) error {
	current := root
	for _, segment := range segments[:len(segments)-1] {
		next, err := descendPath(current, segment)
		if err != nil {
			return err
		}
		current = next
	}

	last := segments[len(segments)-1]
	switch segment := last.(type) {
	case property.KeySegment:
		object, ok := current.(map[string]any)
		if !ok {
			return fmt.Errorf("expected object before key %q", segment.Key())
		}
		if _, ok := object[segment.Key()]; !ok && !allowMissingFinalKey {
			return fmt.Errorf("missing key %q", segment.Key())
		}
		object[segment.Key()] = value
	case property.IndexSegment:
		array, ok := current.([]any)
		if !ok {
			return fmt.Errorf("expected array before index %d", segment.Index())
		}
		if segment.Index() >= len(array) {
			return fmt.Errorf("index %d out of range", segment.Index())
		}
		array[segment.Index()] = value
	default:
		return fmt.Errorf("unsupported path segment %T", segment)
	}
	return nil
}

func removePath(root any, segments []property.PathSegment) error {
	current := root
	for _, segment := range segments[:len(segments)-1] {
		next, err := descendPath(current, segment)
		if err != nil {
			return err
		}
		current = next
	}

	last := segments[len(segments)-1]
	switch segment := last.(type) {
	case property.KeySegment:
		object, ok := current.(map[string]any)
		if !ok {
			return fmt.Errorf("expected object before key %q", segment.Key())
		}
		if _, ok := object[segment.Key()]; !ok {
			return fmt.Errorf("missing key %q", segment.Key())
		}
		delete(object, segment.Key())
	case property.IndexSegment:
		return fmt.Errorf("removing array index %d is not supported", segment.Index())
	default:
		return fmt.Errorf("unsupported path segment %T", segment)
	}
	return nil
}

func descendPath(current any, segment property.PathSegment) (any, error) {
	switch segment := segment.(type) {
	case property.KeySegment:
		object, ok := current.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("expected object before key %q", segment.Key())
		}
		next, ok := object[segment.Key()]
		if !ok {
			return nil, fmt.Errorf("missing key %q", segment.Key())
		}
		return next, nil
	case property.IndexSegment:
		array, ok := current.([]any)
		if !ok {
			return nil, fmt.Errorf("expected array before index %d", segment.Index())
		}
		if segment.Index() >= len(array) {
			return nil, fmt.Errorf("index %d out of range", segment.Index())
		}
		return array[segment.Index()], nil
	default:
		return nil, fmt.Errorf("unsupported path segment %T", segment)
	}
}
