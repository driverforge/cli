package skills

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
)

var replacements = map[string]string{"anvil-driver-dev-cycle": "c4-controller"}

// Replacement maps a retired name to the skill shipped in its place.
func Replacement(name string) string {
	if next, ok := replacements[name]; ok {
		return next
	}
	return name
}

func ownedMarker(root, name string) (marker, []byte, error) {
	dir := filepath.Join(root, name)
	info, err := os.Lstat(dir)
	if err != nil {
		return marker{}, nil, fmt.Errorf("skills: checking install: %w", err)
	}
	if !info.IsDir() {
		return marker{}, nil, ErrNotOwned
	}
	p := filepath.Join(dir, Marker)
	info, err = os.Lstat(p)
	if err != nil || !info.Mode().IsRegular() {
		return marker{}, nil, ErrNotOwned
	}
	data, err := os.ReadFile(p)
	if err != nil {
		return marker{}, nil, fmt.Errorf("skills: reading install marker: %w", err)
	}
	var m marker
	if err := json.Unmarshal(data, &m); err != nil || m.Skill != name {
		return marker{}, nil, ErrNotOwned
	}
	return m, data, nil
}

func filesHash(files map[string][]byte) string {
	h := sha256.New()
	for _, path := range slices.Sorted(maps.Keys(files)) {
		data := files[path]
		fmt.Fprintf(h, "%d:%s%d:", len(path), path, len(data))
		_, _ = h.Write(data)
	}
	return hex.EncodeToString(h.Sum(nil))
}

func installedHash(dir string) (string, error) {
	files := make(map[string][]byte)
	err := filepath.WalkDir(dir, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		if rel == Marker {
			return nil
		}
		if !entry.Type().IsRegular() {
			return fs.ErrInvalid
		}
		files[filepath.ToSlash(rel)], err = os.ReadFile(path)
		return err
	})
	if err != nil {
		return "", err
	}
	return filesHash(files), nil
}

func uneditedRetired(dir, name string, m marker, data []byte) bool {
	if m.Hash != "" {
		hash, err := installedHash(dir)
		return err == nil && hash == m.Hash
	}
	// Old clients had no digest. Only remove copies that match the last
	// shipped legacy source at the version recorded in their marker.
	files, err := embeddedFiles(name, m.CLIVersion)
	if err != nil {
		return false
	}
	files[Marker] = data
	return same(dir, files)
}

// Retirement describes the removed owned skill and its optional backup.
type Retirement struct {
	Backup      string
	RemovedLink string
}

// Retire removes a managed skill after its managed replacement has been
// installed. Edited copies are kept in a hidden backup directory.
func Retire(root, name string, link bool) (Retirement, error) {
	var result Retirement
	next := Replacement(name)
	if next == name {
		return result, fmt.Errorf("skills: %q is not retired", name)
	}
	m, markerData, err := ownedMarker(root, name)
	if err != nil {
		return result, err
	}
	if _, _, err := ownedMarker(root, next); err != nil {
		return result, err
	}
	old := filepath.Join(root, name)
	scratch, err := retirementDir(root, name)
	if err != nil {
		return result, err
	}
	saved := filepath.Join(scratch, name)
	if err := os.Rename(old, saved); err != nil {
		_ = os.Remove(scratch)
		return result, fmt.Errorf("skills: moving retired skill: %w", err)
	}
	result.Backup = saved
	if uneditedRetired(saved, name, m, markerData) {
		if err := os.RemoveAll(scratch); err != nil {
			return result, fmt.Errorf("skills: removing retired skill: %w", err)
		}
		result.Backup = ""
	}
	if link {
		result.RemovedLink, err = removeOwnedClaudeLink(root, name)
	}
	return result, err
}

func retirementDir(root, name string) (string, error) {
	dir, err := os.MkdirTemp(root, ".driverforge-backup-"+name+"-")
	if err != nil {
		return "", fmt.Errorf("skills: creating backup: %w", err)
	}
	return dir, nil
}

func removeOwnedClaudeLink(root, name string) (string, error) {
	installRoot := filepath.Dir(filepath.Dir(root))
	rel := filepath.Join(".claude", "skills", name)
	p := filepath.Join(installRoot, rel)
	target, err := os.Readlink(p)
	if err != nil || target != filepath.Join("..", "..", ".agents", "skills", name) {
		return "", nil
	}
	if err := os.Remove(p); err != nil {
		return "", fmt.Errorf("skills: removing retired link: %w", err)
	}
	return filepath.ToSlash(rel), nil
}
