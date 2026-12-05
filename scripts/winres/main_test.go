package main

import (
	"bytes"
	"testing"

	"github.com/tc-hib/winres"
)

func TestNumericVersion(t *testing.T) {
	for build, want := range map[string]string{
		"v1.2.3":          "1.2.3.0",
		"v0.10.0":         "0.10.0.0",
		"v65535.0.1":      "65535.0.1.0",
		"v65536.0.1":      "0.0.0.0", // over the field's 16 bits
		"ci-0123456789ab": "0.0.0.0",
		"v1.2.3-rc1":      "0.0.0.0",
		"":                "0.0.0.0",
	} {
		if got := numericVersion(build); got != want {
			t.Errorf("numericVersion(%q) = %q, want %q", build, got, want)
		}
	}
}

// The resources hold the icon where Wails looks for it, and write as an
// object file for each architecture Go builds Windows programs for.
func TestResources(t *testing.T) {
	rs, err := resources("Potato", "potato-ui.exe", "ci-0123456789abcdef")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := rs.GetIcon(winres.ID(iconID)); err != nil {
		t.Fatalf("no icon at ID %d: %v", iconID, err)
	}
	for _, arch := range []winres.Arch{winres.ArchI386, winres.ArchAMD64, winres.ArchARM64} {
		var buf bytes.Buffer
		if err := rs.WriteObject(&buf, arch); err != nil {
			t.Fatalf("%s: %v", arch, err)
		}
		if buf.Len() == 0 {
			t.Fatalf("%s: empty object", arch)
		}
	}
}

func TestRunNeedsNames(t *testing.T) {
	if err := run("", winres.ArchAMD64, "Potato", "potato-ui.exe", ""); err == nil {
		t.Fatal("ran without an output file")
	}
	if err := run(t.TempDir()+"/x.syso", winres.ArchAMD64, "", "potato-ui.exe", ""); err == nil {
		t.Fatal("ran without a description")
	}
}
