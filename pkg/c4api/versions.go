// Package c4api describes when each DriverWorks host call was introduced, as
// the Control4 definitions publish it.
package c4api

// VersionTable maps DriverWorks calls to the Control4 OS release that
// introduced them.
type VersionTable struct {
	Source          string            `json:"source"`
	Revision        string            `json:"revision"`
	Versions        map[string]string `json:"versions"`
	NoStatedVersion []string          `json:"no_stated_version"`
}

// Since returns the table's first release of a host call, or empty when the
// reference doesn't give one. Names use C4:Method, as in DriverWorks.
func (v VersionTable) Since(name string) string { return v.Versions[name] }
