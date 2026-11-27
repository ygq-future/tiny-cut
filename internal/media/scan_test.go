package media

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestNaturalLess(t *testing.T) {
	input := []string{"10.mp4", "2.mp4", "1.mp4", "clip_10.mp4", "clip_2.mp4", "clip_01.mp4", "B.mp4", "a.mp4"}
	want := []string{"1.mp4", "2.mp4", "10.mp4", "a.mp4", "B.mp4", "clip_01.mp4", "clip_2.mp4", "clip_10.mp4"}

	got := slices.Clone(input)
	slices.SortFunc(got, func(a, b string) int {
		if NaturalLess(a, b) {
			return -1
		}
		if NaturalLess(b, a) {
			return 1
		}
		return 0
	})

	if !slices.Equal(got, want) {
		t.Fatalf("natural sort mismatch:\ngot:  %v\nwant: %v", got, want)
	}

	// Verify strict weak ordering across equal-numeric leading-zero variants and huge integers.
	if !NaturalLess("clip_1.mp4", "clip_01.mp4") {
		t.Fatal("expected fewer leading zeros to sort before more leading zeros")
	}
	if NaturalLess("clip_01.mp4", "clip_1.mp4") {
		t.Fatal("expected NaturalLess to be asymmetric")
	}
	if !NaturalLess("999999999999999999999.mp4", "1000000000000000000000.mp4") {
		t.Fatal("expected large integer strings to sort numerically without overflow")
	}
}

func TestCollectVideoFiles_RecursiveNaturalSortFilterAndDedup(t *testing.T) {
	root := t.TempDir()
	sub := filepath.Join(root, "nested")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}

	writeStub := func(path string) {
		t.Helper()
		if err := os.WriteFile(path, []byte("stub"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	v10 := filepath.Join(root, "10.mp4")
	v2 := filepath.Join(sub, "2.MKV")
	v1 := filepath.Join(root, "1.mov")
	txt := filepath.Join(root, "notes.txt")
	jpg := filepath.Join(sub, "cover.jpg")

	writeStub(v10)
	writeStub(v2)
	writeStub(v1)
	writeStub(txt)
	writeStub(jpg)

	// Pass the folder plus an explicit duplicate of 10.mp4 and an extra non-video file.
	files, skippedDups, ignored := CollectVideoFiles([]string{root, v10, txt, filepath.Join(root, "missing.mp4")})
	if skippedDups != 1 {
		t.Fatalf("expected 1 intra-batch duplicate, got %d", skippedDups)
	}
	if ignored != 3 {
		t.Fatalf("expected 3 ignored non-video entries (2 in folder + 1 explicit), got %d", ignored)
	}
	if len(files) != 3 {
		t.Fatalf("expected 3 unique video files, got %d: %v", len(files), files)
	}

	gotNames := []string{
		filepath.Base(files[0]),
		filepath.Base(files[1]),
		filepath.Base(files[2]),
	}
	wantNames := []string{"1.mov", "2.MKV", "10.mp4"}
	if !slices.Equal(gotNames, wantNames) {
		t.Fatalf("unexpected collected order: got %v, want %v", gotNames, wantNames)
	}
}

func TestCollectVideoFiles_PreservesExplicitInputOrder(t *testing.T) {
	dir := t.TempDir()
	zPath := filepath.Join(dir, "z_last.mp4")
	aPath := filepath.Join(dir, "a_first.mp4")
	mPath := filepath.Join(dir, "m_mid.mp4")
	for _, p := range []string{zPath, aPath, mPath} {
		if err := os.WriteFile(p, []byte("stub"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	files, _, _ := CollectVideoFiles([]string{zPath, aPath, mPath})
	got := []string{filepath.Base(files[0]), filepath.Base(files[1]), filepath.Base(files[2])}
	want := []string{"z_last.mp4", "a_first.mp4", "m_mid.mp4"}
	if !slices.Equal(got, want) {
		t.Fatalf("expected explicit drag order %v, got %v", want, got)
	}
}
