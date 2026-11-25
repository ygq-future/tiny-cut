package main

import "testing"

func TestValidateVersionParity(t *testing.T) {
	if err := validateVersionParity("0.1.0", ""); err != nil {
		t.Fatalf("expected valid canonical version, got error: %v", err)
	}
	if err := validateVersionParity("0.1.0", "v0.1.0"); err != nil {
		t.Fatalf("expected matching release tag, got error: %v", err)
	}
	if err := validateVersionParity("0.1.0", "v0.2.0"); err == nil {
		t.Fatal("expected mismatch error for differing RELEASE_TAG")
	}
	if err := validateVersionParity("invalid", ""); err == nil {
		t.Fatal("expected error for non-semver VERSION")
	}
}

func TestValidateCommitMessage(t *testing.T) {
	valid := []string{
		"chore: bootstrap project skeleton and quality gate\n",
		"feat(timeline): add single-key ripple trim\n\nDetailed body line.\n",
		"fix!: normalize VFR timestamps on export\n# git comment line\n",
		"Merge branch 'main' into feat/preview\n",
		"Revert \"feat: add clip split\"\n",
	}
	for _, msg := range valid {
		if err := validateCommitMessage(msg); err != nil {
			t.Errorf("expected valid commit message %q, got error: %v", msg, err)
		}
	}

	invalid := []string{
		"",
		"# only comments\n",
		"updated stuff\n",
		"unknown: not an allowed type\n",
		"feat: missing blank line\nsecond line immediately\n",
	}
	for _, msg := range invalid {
		if err := validateCommitMessage(msg); err == nil {
			t.Errorf("expected invalid commit message %q to fail", msg)
		}
	}
}
