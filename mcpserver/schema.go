package mcpserver

import (
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"unicode/utf8"
)

// Schema is the subset of JSON Schema the tools use. It is both what
// tools/list advertises and what a call's arguments are checked against, so
// the two cannot drift apart.
type Schema struct {
	Type                 string             `json:"type"`
	Description          string             `json:"description,omitempty"`
	Properties           map[string]*Schema `json:"properties,omitempty"`
	Required             []string           `json:"required,omitempty"`
	AdditionalProperties *bool              `json:"additionalProperties,omitempty"`
	MinLength            *int               `json:"minLength,omitempty"`
	MaxLength            *int               `json:"maxLength,omitempty"`
	Minimum              *int               `json:"minimum,omitempty"`
	Maximum              *int               `json:"maximum,omitempty"`
}

func object(required []string, properties map[string]*Schema) *Schema {
	closed := false
	return &Schema{Type: "object", Properties: properties, Required: required, AdditionalProperties: &closed}
}

func text(description string, minLength, maxLength int) *Schema {
	return &Schema{Type: "string", Description: description, MinLength: &minLength, MaxLength: &maxLength}
}

func integer(description string, minimum, maximum int) *Schema {
	return &Schema{Type: "integer", Description: description, Minimum: &minimum, Maximum: &maximum}
}

// validate checks a call's arguments, decoded as JSON, against the schema.
// Strings count characters, not bytes, as the services do.
func (s *Schema) validate(path string, value any) error {
	switch s.Type {
	case "object":
		fields, ok := value.(map[string]any)
		if !ok {
			return fmt.Errorf("%s must be an object", path)
		}
		for _, name := range s.Required {
			if _, ok := fields[name]; !ok {
				return fmt.Errorf("%s is required", join(path, name))
			}
		}
		names := make([]string, 0, len(fields))
		for name := range fields {
			names = append(names, name)
		}
		sort.Strings(names)
		for _, name := range names {
			property, ok := s.Properties[name]
			if !ok {
				if s.AdditionalProperties != nil && !*s.AdditionalProperties {
					return fmt.Errorf("%s is not an argument of this tool", join(path, name))
				}
				continue
			}
			if err := property.validate(join(path, name), fields[name]); err != nil {
				return err
			}
		}
	case "string":
		str, ok := value.(string)
		if !ok {
			return fmt.Errorf("%s must be a string", path)
		}
		length := utf8.RuneCountInString(str)
		if s.MinLength != nil && length < *s.MinLength {
			return fmt.Errorf("%s must not be empty", path)
		}
		if s.MaxLength != nil && length > *s.MaxLength {
			return fmt.Errorf("%s is longer than %d characters", path, *s.MaxLength)
		}
	case "integer":
		number, ok := value.(float64)
		if !ok || number != float64(int64(number)) {
			return fmt.Errorf("%s must be a whole number", path)
		}
		if s.Minimum != nil && number < float64(*s.Minimum) {
			return fmt.Errorf("%s must be at least %d", path, *s.Minimum)
		}
		if s.Maximum != nil && number > float64(*s.Maximum) {
			return fmt.Errorf("%s must be at most %d", path, *s.Maximum)
		}
	default:
		return fmt.Errorf("%s has a schema type %q this server does not check", path, s.Type)
	}
	return nil
}

func join(path, name string) string {
	if path == "" {
		return name
	}
	return path + "." + name
}

// decodeArguments checks raw arguments against the schema and decodes them
// into out. Missing arguments are an empty object.
func decodeArguments(schema *Schema, raw json.RawMessage, out any) error {
	if len(raw) == 0 || string(raw) == "null" {
		raw = json.RawMessage("{}")
	}
	var value any
	if err := json.Unmarshal(raw, &value); err != nil {
		return fmt.Errorf("arguments are not valid JSON: %v", err)
	}
	if err := schema.validate("", value); err != nil {
		return err
	}
	return json.Unmarshal(raw, out)
}

// checkSchema reports a schema the validator cannot enforce in full.
func checkSchema(name string, s *Schema) error {
	if s == nil || s.Type != "object" {
		return fmt.Errorf("tool %s: the input schema must be an object", name)
	}
	if s.AdditionalProperties == nil || *s.AdditionalProperties {
		return fmt.Errorf("tool %s: the input schema must refuse unknown arguments", name)
	}
	for _, required := range s.Required {
		if _, ok := s.Properties[required]; !ok {
			return fmt.Errorf("tool %s: required argument %s has no schema", name, required)
		}
	}
	for property, schema := range s.Properties {
		if !slices.Contains([]string{"string", "integer"}, schema.Type) {
			return fmt.Errorf("tool %s: argument %s has type %q, which the server does not check", name, property, schema.Type)
		}
		if schema.Description == "" {
			return fmt.Errorf("tool %s: argument %s has no description", name, property)
		}
	}
	return nil
}
