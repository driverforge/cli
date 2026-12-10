// Package control4os compares Control4 OS release versions.
package control4os

import (
	"cmp"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

type Version [3]uint32

var release = regexp.MustCompile(`^([0-9]+)\.([0-9]+)\.([0-9]+)$`)
var controller = regexp.MustCompile(`^([0-9]+\.[0-9]+\.[0-9]+)(\.[0-9]+)?(-[A-Za-z0-9.-]+)?$`)

// Parse parses a major.minor.patch release.
func Parse(s string) (Version, error) {
	var v Version
	fields := release.FindStringSubmatch(strings.TrimSpace(s))
	if fields == nil {
		return v, fmt.Errorf("control4 os: expected a major.minor.patch version, got %q", s)
	}
	for i, field := range fields[1:] {
		n, err := strconv.ParseUint(field, 10, 32)
		if err != nil {
			return Version{}, fmt.Errorf("control4 os: invalid version %q: %w", s, err)
		}
		v[i] = uint32(n)
	}
	return v, nil
}

// ParseController strips Director's optional build number and suffix.
func ParseController(s string) (Version, error) {
	m := controller.FindStringSubmatch(strings.TrimSpace(s))
	if m == nil {
		return Version{}, fmt.Errorf("control4 os: invalid Director version %q", s)
	}
	return Parse(m[1])
}

func (v Version) Compare(other Version) int {
	for i := range v {
		if order := cmp.Compare(v[i], other[i]); order != 0 {
			return order
		}
	}
	return 0
}

func (v Version) String() string { return fmt.Sprintf("%d.%d.%d", v[0], v[1], v[2]) }

// Oldest returns the oldest release. An empty list has no declared minimum.
func Oldest(versions []string) (string, error) {
	var oldest Version
	for i, s := range versions {
		v, err := Parse(s)
		if err != nil {
			return "", err
		}
		if i == 0 || v.Compare(oldest) < 0 {
			oldest = v
		}
	}
	if len(versions) == 0 {
		return "", nil
	}
	return oldest.String(), nil
}
