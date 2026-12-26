package c4z

import (
	"fmt"
	"regexp"
)

// configRef is a placeholder a build fills in a configuration's config
// override: ${mock.<name>.host}, the address a device mock is reached at.
var configRef = regexp.MustCompile(`\$\{(mock\.[A-Za-z_][A-Za-z0-9_]*\.host)\}`)

// ConfigReferences lists the placeholders in a config override, each once, in
// the order they first appear.
func ConfigReferences(src []byte) []string {
	var refs []string
	seen := map[string]bool{}
	for _, m := range configRef.FindAllSubmatch(src, -1) {
		if name := string(m[1]); !seen[name] {
			seen[name] = true
			refs = append(refs, name)
		}
	}
	return refs
}

// ConfigValueMissingError is returned when a configuration's config override
// uses a placeholder the build was given no value for.
type ConfigValueMissingError struct {
	Configuration string
	Name          string
}

func (e *ConfigValueMissingError) Error() string {
	return fmt.Sprintf("config.%s.lua uses ${%s}, which has no value", e.Configuration, e.Name)
}

// fillConfig replaces each placeholder in a config override with its value.
func fillConfig(src []byte, configuration string, values map[string]string) ([]byte, error) {
	for _, name := range ConfigReferences(src) {
		if _, ok := values[name]; !ok {
			return nil, &ConfigValueMissingError{Configuration: configuration, Name: name}
		}
	}
	return configRef.ReplaceAllFunc(src, func(m []byte) []byte {
		return []byte(values[string(configRef.FindSubmatch(m)[1])])
	}), nil
}
