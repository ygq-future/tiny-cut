package app

import "testing"

func TestMetadataVersionString(t *testing.T) {
	meta := NewMetadata()
	if meta.Name != Name {
		t.Fatalf("expected Name %q, got %q", Name, meta.Name)
	}
	if meta.Version == "" {
		t.Fatal("expected non-empty Version")
	}
	expected := Name + " v" + meta.Version
	if got := meta.VersionString(); got != expected {
		t.Fatalf("expected VersionString %q, got %q", expected, got)
	}
}

func TestDefaultWindowOptions(t *testing.T) {
	meta := NewMetadata()
	if meta.DisplayName != DisplayName {
		t.Fatalf("expected DisplayName %q, got %q", DisplayName, meta.DisplayName)
	}
	opts := DefaultWindowOptions(meta)
	if opts.Title != DisplayName {
		t.Fatalf("expected Title %q, got %q", DisplayName, opts.Title)
	}
	if opts.MinWidth != 1024 || opts.MinHeight != 640 {
		t.Fatalf("expected minimum size 1024x640, got %dx%d", opts.MinWidth, opts.MinHeight)
	}
	if opts.Content == nil {
		t.Fatal("expected non-nil native UI Content")
	}
}
