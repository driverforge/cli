// Package c4api provides the generated DriverWorks host API availability data.
// The JSON data is usable independently of Go by tools such as Harness.
package c4api

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"io"
	"sync"
)

//go:embed versions.json
var document []byte

type VersionTable struct {
	Source          string            `json:"source"`
	Revision        string            `json:"revision"`
	Versions        map[string]string `json:"versions"`
	NoStatedVersion []string          `json:"no_stated_version"`
}

var table = sync.OnceValues(func() (VersionTable, error) {
	var v VersionTable
	if err := json.Unmarshal(document, &v); err != nil {
		return v, fmt.Errorf("driverworks versions: %w", err)
	}
	return v, nil
})

// Since returns the documented first release of a host call, or empty when
// the reference does not give one. Names use C4:Method, as in DriverWorks.
func Since(name string) (string, error) {
	v, err := table()
	return v.Versions[name], err
}

// WriteVersions writes the exact embedded data for another consumer.
func WriteVersions(w io.Writer) error {
	if _, err := w.Write(document); err != nil {
		return fmt.Errorf("driverworks versions: %w", err)
	}
	return nil
}

// Since returns the table's first release of a host call, or empty when the
// reference doesn't give one.
func (v VersionTable) Since(name string) string { return v.Versions[name] }

// Embedded returns the table built into this binary, for when no
// definitions are available.
func Embedded() (VersionTable, error) { return table() }
