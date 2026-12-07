package media

import (
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"unicode"
)

var supportedVideoExtensions = []string{
	"mp4", "mov", "mkv", "flv", "ts", "m2ts", "mts",
	"webm", "avi", "wmv", "m4v", "mpg", "mpeg", "3gp", "ogv",
}

var supportedVideoExtSet = func() map[string]struct{} {
	m := make(map[string]struct{}, len(supportedVideoExtensions))
	for _, ext := range supportedVideoExtensions {
		m[ext] = struct{}{}
	}
	return m
}()

// VideoExtensions returns the supported video filename extensions without leading dots.
func VideoExtensions() []string {
	out := make([]string, len(supportedVideoExtensions))
	copy(out, supportedVideoExtensions)
	return out
}

// IsSupportedVideoFile reports whether path has a recognized video file extension.
func IsSupportedVideoFile(path string) bool {
	ext := strings.ToLower(strings.TrimPrefix(filepath.Ext(path), "."))
	_, ok := supportedVideoExtSet[ext]
	return ok
}

var normPathKeyCache sync.Map // absolute path -> canonical lowercase path

// NormalizePathKey returns a canonical case-insensitive path key for Windows deduplication.
func NormalizePathKey(path string) string {
	if path == "" {
		return ""
	}
	if v, ok := normPathKeyCache.Load(path); ok {
		return v.(string)
	}
	cleaned := filepath.Clean(path)
	if abs, err := filepath.Abs(cleaned); err == nil {
		cleaned = abs
	}
	key := strings.ToLower(cleaned)
	if len(path) > 2 && path[1] == ':' && (path[2] == '\\' || path[2] == '/') {
		normPathKeyCache.Store(path, key)
	}
	return key
}

// NaturalLess compares two strings in natural order so embedded numbers sort numerically
// (e.g. "1.mp4" < "2.mp4" < "10.mp4") while guaranteeing strict weak ordering.
func NaturalLess(a, b string) bool {
	ra := []rune(a)
	rb := []rune(b)
	ia, ib := 0, 0

	for ia < len(ra) && ib < len(rb) {
		if isASCIIDigit(ra[ia]) && isASCIIDigit(rb[ib]) {
			ea := consumeDigits(ra, ia)
			eb := consumeDigits(rb, ib)

			cmp := compareDigitRuns(ra[ia:ea], rb[ib:eb])
			if cmp != 0 {
				return cmp < 0
			}
			ia, ib = ea, eb
			continue
		}

		la := unicode.ToLower(ra[ia])
		lb := unicode.ToLower(rb[ib])
		if la != lb {
			return la < lb
		}
		ia++
		ib++
	}

	if ia != len(ra) || ib != len(rb) {
		return ia == len(ra)
	}
	return a < b
}

func isASCIIDigit(r rune) bool {
	return r >= '0' && r <= '9'
}

func consumeDigits(runes []rune, start int) int {
	i := start
	for i < len(runes) && isASCIIDigit(runes[i]) {
		i++
	}
	return i
}

func compareDigitRuns(da, db []rune) int {
	ta := trimLeadingZeros(da)
	tb := trimLeadingZeros(db)

	if len(ta) != len(tb) {
		if len(ta) < len(tb) {
			return -1
		}
		return 1
	}

	for i := range ta {
		if ta[i] != tb[i] {
			if ta[i] < tb[i] {
				return -1
			}
			return 1
		}
	}

	if len(da) != len(db) {
		if len(da) < len(db) {
			return -1
		}
		return 1
	}
	return 0
}

func trimLeadingZeros(runes []rune) []rune {
	i := 0
	for i < len(runes) && runes[i] == '0' {
		i++
	}
	return runes[i:]
}

// CollectVideoFiles expands files and directories into a deduplicated list of supported
// video file paths while preserving explicit input order (entries within a single directory
// are sorted naturally), along with intra-batch duplicate and non-video counts.
func CollectVideoFiles(inputs []string) (files []string, skippedDuplicates int, ignoredNonVideo int) {
	seen := make(map[string]struct{}, len(inputs))

	addFile := func(p string, dst *[]string) {
		if !IsSupportedVideoFile(p) {
			ignoredNonVideo++
			return
		}
		cleaned := filepath.Clean(p)
		if abs, err := filepath.Abs(cleaned); err == nil {
			cleaned = abs
		}
		key := NormalizePathKey(cleaned)
		if _, exists := seen[key]; exists {
			skippedDuplicates++
			return
		}
		seen[key] = struct{}{}
		*dst = append(*dst, cleaned)
	}

	for _, raw := range inputs {
		if strings.TrimSpace(raw) == "" {
			continue
		}
		info, err := os.Stat(raw)
		if err != nil {
			continue
		}
		if !info.IsDir() {
			addFile(raw, &files)
			continue
		}

		var dirFiles []string
		_ = filepath.WalkDir(raw, func(entryPath string, d fs.DirEntry, walkErr error) error {
			if walkErr == nil && !d.IsDir() {
				addFile(entryPath, &dirFiles)
			}
			return nil
		})
		slices.SortFunc(dirFiles, func(a, b string) int {
			ba := filepath.Base(a)
			bb := filepath.Base(b)
			if NaturalLess(ba, bb) {
				return -1
			}
			if NaturalLess(bb, ba) {
				return 1
			}
			if NaturalLess(a, b) {
				return -1
			}
			if NaturalLess(b, a) {
				return 1
			}
			return 0
		})
		files = append(files, dirFiles...)
	}

	return files, skippedDuplicates, ignoredNonVideo
}
