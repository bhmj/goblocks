package app

import (
	"fmt"
	"io"
	"net/url"
	"reflect"
	"regexp"
	"strings"

	"gopkg.in/yaml.v3"
)

const redacted = "[REDACTED]"

var (
	reSecretName     = regexp.MustCompile(`(?i)(passw|passphrase|secret|token|credential|dsn|connstr|key$|keys$)`)
	reSecretDescr    = regexp.MustCompile(`(?i)(password|secret)`)
	reInlinePassword = regexp.MustCompile(`(?i)password\s*=`)
)

// writeConfig prints the complete config with secrets redacted.
//
// A value is considered secret if its field is tagged `secret:"true"`, or if the field name or description
// looks like one, or if the value itself contains a password. Use `secret:"false"` to print a field whose
// name or description is misleading.
func (a *application) writeConfig(w io.Writer) error {
	allConfigs := &yaml.Node{Kind: yaml.MappingNode}
	add := func(name string, cfg any) error {
		node := &yaml.Node{}
		if err := node.Encode(cfg); err != nil {
			return fmt.Errorf("encode %s config: %w", name, err)
		}
		redactNode(node, reflect.TypeOf(cfg), false)
		allConfigs.Content = append(allConfigs.Content, &yaml.Node{Kind: yaml.ScalarNode, Value: name}, node)
		return nil
	}

	if err := add("app", a.cfg); err != nil {
		return err
	}
	for name, service := range a.serviceDefs {
		if err := add(name, service.Config); err != nil {
			return err
		}
	}

	encoder := yaml.NewEncoder(w)
	encoder.SetIndent(2) //nolint:mnd
	if err := encoder.Encode(allConfigs); err != nil {
		return fmt.Errorf("encode config: %w", err)
	}
	return encoder.Close()
}

// redactNode replaces secrets in the YAML representation of a value of type typ. typ may be nil if unknown.
func redactNode(node *yaml.Node, typ reflect.Type, secret bool) {
	for typ != nil && typ.Kind() == reflect.Pointer {
		typ = typ.Elem()
	}

	switch node.Kind {
	case yaml.MappingNode:
		for i := 0; i+1 < len(node.Content); i += 2 {
			key, value := node.Content[i], node.Content[i+1]
			valueType, valueSecret := describeKey(typ, key.Value, value)
			redactNode(value, valueType, secret || valueSecret)
		}
	case yaml.SequenceNode:
		var elem reflect.Type
		if typ != nil && (typ.Kind() == reflect.Slice || typ.Kind() == reflect.Array) {
			elem = typ.Elem()
		}
		for _, item := range node.Content {
			redactNode(item, elem, secret)
		}
	case yaml.ScalarNode:
		// empty values are left as is: it helps to see that a secret is not set
		if node.Value != "" && node.Tag != "!!null" && (secret || hasInlinePassword(node.Value)) {
			node.SetString(redacted)
		}
	case yaml.DocumentNode, yaml.AliasNode:
	}
}

// describeKey returns the type of the value stored under the YAML key and whether the value is secret.
func describeKey(parent reflect.Type, key string, value *yaml.Node) (reflect.Type, bool) {
	looksSecret := reSecretName.MatchString(key)
	if parent == nil {
		return nil, looksSecret
	}
	if parent.Kind() == reflect.Map {
		return parent.Elem(), looksSecret
	}
	field, found := fieldByYAMLKey(parent, key)
	if !found {
		return nil, looksSecret
	}
	if tag, ok := field.Tag.Lookup("secret"); ok {
		return field.Type, tag == "true"
	}
	fieldType := field.Type
	for fieldType.Kind() == reflect.Pointer {
		fieldType = fieldType.Elem()
	}
	if fieldType.Kind() == reflect.Bool || (fieldType.Kind() == reflect.Struct && value.Kind == yaml.MappingNode) {
		return field.Type, false // flags are not secrets; struct fields are examined one by one
	}
	return field.Type, looksSecret || reSecretDescr.MatchString(field.Tag.Get("description"))
}

func fieldByYAMLKey(typ reflect.Type, key string) (reflect.StructField, bool) {
	if typ.Kind() != reflect.Struct {
		return reflect.StructField{}, false
	}
	for i := range typ.NumField() {
		field := typ.Field(i)
		name, options, _ := strings.Cut(field.Tag.Get("yaml"), ",")
		if strings.Contains(options, "inline") {
			inlined := field.Type
			if inlined.Kind() == reflect.Pointer {
				inlined = inlined.Elem()
			}
			if f, found := fieldByYAMLKey(inlined, key); found {
				return f, true
			}
			continue
		}
		if name == "" {
			name = strings.ToLower(field.Name) // yaml.v3 default
		}
		if name == key {
			return field, true
		}
	}
	return reflect.StructField{}, false
}

// hasInlinePassword detects URLs with a password and "password=..." connection strings.
func hasInlinePassword(value string) bool {
	if reInlinePassword.MatchString(value) {
		return true
	}
	u, err := url.Parse(value)
	if err != nil || u.User == nil {
		return false
	}
	_, found := u.User.Password()
	return found
}
