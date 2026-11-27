package updater

import (
	"fmt"
	"strconv"
	"strings"
)

// SemVer represents a parsed Semantic Version 2.0.0 value.
type SemVer struct {
	Major      int
	Minor      int
	Patch      int
	PreRelease []string
	Build      string
}

// ParseSemVer parses a semantic version string with an optional leading 'v' or 'V'.
func ParseSemVer(raw string) (SemVer, error) {
	s := strings.TrimSpace(raw)
	s = strings.TrimPrefix(s, "v")
	s = strings.TrimPrefix(s, "V")
	if s == "" {
		return SemVer{}, fmt.Errorf("empty semantic version")
	}

	var build string
	if idx := strings.IndexByte(s, '+'); idx >= 0 {
		build = s[idx+1:]
		s = s[:idx]
		if build == "" {
			return SemVer{}, fmt.Errorf("invalid build metadata in %q", raw)
		}
	}

	var pre []string
	if idx := strings.IndexByte(s, '-'); idx >= 0 {
		preStr := s[idx+1:]
		s = s[:idx]
		if preStr == "" {
			return SemVer{}, fmt.Errorf("empty pre-release in %q", raw)
		}
		pre = strings.Split(preStr, ".")
		for _, id := range pre {
			if id == "" || !isValidPreReleaseID(id) {
				return SemVer{}, fmt.Errorf("invalid pre-release identifier %q in %q", id, raw)
			}
		}
	}

	core := strings.Split(s, ".")
	if len(core) != 3 {
		return SemVer{}, fmt.Errorf("invalid semantic version %q", raw)
	}
	major, err := parseNonNegIntNoLeadingZero(core[0])
	if err != nil {
		return SemVer{}, fmt.Errorf("invalid major version in %q: %w", raw, err)
	}
	minor, err := parseNonNegIntNoLeadingZero(core[1])
	if err != nil {
		return SemVer{}, fmt.Errorf("invalid minor version in %q: %w", raw, err)
	}
	patch, err := parseNonNegIntNoLeadingZero(core[2])
	if err != nil {
		return SemVer{}, fmt.Errorf("invalid patch version in %q: %w", raw, err)
	}

	return SemVer{
		Major:      major,
		Minor:      minor,
		Patch:      patch,
		PreRelease: pre,
		Build:      build,
	}, nil
}

// Compare compares v against other according to SemVer 2.0.0 precedence (-1, 0, or +1).
func (v SemVer) Compare(other SemVer) int {
	if v.Major != other.Major {
		return cmpInt(v.Major, other.Major)
	}
	if v.Minor != other.Minor {
		return cmpInt(v.Minor, other.Minor)
	}
	if v.Patch != other.Patch {
		return cmpInt(v.Patch, other.Patch)
	}

	switch {
	case len(v.PreRelease) == 0 && len(other.PreRelease) == 0:
		return 0
	case len(v.PreRelease) == 0:
		return 1
	case len(other.PreRelease) == 0:
		return -1
	}

	n := min(len(v.PreRelease), len(other.PreRelease))
	for i := range n {
		if c := comparePreReleaseID(v.PreRelease[i], other.PreRelease[i]); c != 0 {
			return c
		}
	}
	return cmpInt(len(v.PreRelease), len(other.PreRelease))
}

// CompareSemVer parses and compares two SemVer strings (-1 if a < b, 0 if equal, +1 if a > b).
func CompareSemVer(a, b string) (int, error) {
	va, err := ParseSemVer(a)
	if err != nil {
		return 0, err
	}
	vb, err := ParseSemVer(b)
	if err != nil {
		return 0, err
	}
	return va.Compare(vb), nil
}

// IsNewer reports whether latest represents a strictly newer SemVer than current.
func IsNewer(current, latest string) (bool, error) {
	c, err := CompareSemVer(current, latest)
	if err != nil {
		return false, err
	}
	return c < 0, nil
}

func parseNonNegIntNoLeadingZero(s string) (int, error) {
	if s == "" {
		return 0, fmt.Errorf("empty numeric component")
	}
	if len(s) > 1 && s[0] == '0' {
		return 0, fmt.Errorf("leading zero in %q", s)
	}
	for i := range len(s) {
		if s[i] < '0' || s[i] > '9' {
			return 0, fmt.Errorf("non-digit character in %q", s)
		}
	}
	return strconv.Atoi(s)
}

func isValidPreReleaseID(s string) bool {
	if isNumericID(s) {
		return len(s) == 1 || s[0] != '0'
	}
	for i := range len(s) {
		ch := s[i]
		isAlpha := (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z')
		isDigit := ch >= '0' && ch <= '9'
		if !isAlpha && !isDigit && ch != '-' {
			return false
		}
	}
	return true
}

func isNumericID(s string) bool {
	if s == "" {
		return false
	}
	for i := range len(s) {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func comparePreReleaseID(a, b string) int {
	aNum := isNumericID(a)
	bNum := isNumericID(b)
	switch {
	case aNum && bNum:
		ai, _ := strconv.Atoi(a)
		bi, _ := strconv.Atoi(b)
		return cmpInt(ai, bi)
	case aNum && !bNum:
		return -1
	case !aNum && bNum:
		return 1
	default:
		if a < b {
			return -1
		}
		if a > b {
			return 1
		}
		return 0
	}
}

func cmpInt(a, b int) int {
	if a < b {
		return -1
	}
	if a > b {
		return 1
	}
	return 0
}
