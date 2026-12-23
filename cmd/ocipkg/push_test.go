package main

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestCollectPackages(t *testing.T) {
	dir := t.TempDir()
	nested := filepath.Join(dir, "nested")
	if err := os.Mkdir(nested, 0o700); err != nil {
		t.Fatal(err)
	}
	deb := filepath.Join(nested, "test_1_all.deb")
	rpm := filepath.Join(dir, "test-1.noarch.rpm")
	for _, path := range []string{deb, rpm, filepath.Join(dir, "README.txt")} {
		if err := os.WriteFile(path, []byte("fixture"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, err := collectPackages(dir, nil, "", 1024); err == nil {
		t.Fatal("inferred a format for a mixed directory")
	}
	files, format, err := collectPackages(dir, []string{deb}, "apt", 1024)
	if err != nil || format != "apt" || !slices.Equal(files, []string{deb}) {
		t.Fatalf("filtered files = %v, format = %q, err = %v", files, format, err)
	}
	if _, _, err := collectPackages(dir, []string{rpm}, "apt", 1024); err == nil {
		t.Fatal("accepted explicit RPM for an APT destination")
	}
	files, format, err = collectPackages("", []string{rpm}, "", 1024)
	if err != nil || format != "rpm" || !slices.Equal(files, []string{rpm}) {
		t.Fatalf("explicit files = %v, format = %q, err = %v", files, format, err)
	}
}

func TestReadPasswordFile(t *testing.T) {
	file := filepath.Join(t.TempDir(), "password")
	for _, test := range []struct {
		input string
		want  string
	}{
		{"test secret\n", "test secret"},
		{"literal'$value\r\n", "literal'$value"},
		{"\n", ""},
		{"user\npassword\n", ""},
	} {
		if err := os.WriteFile(file, []byte(test.input), 0o600); err != nil {
			t.Fatal(err)
		}
		got, err := readPasswordFile(file)
		if (err != nil) != (test.want == "") || got != test.want {
			t.Errorf("readPasswordFile(%q) = %q, %v; want %q", test.input, got, err, test.want)
		}
	}
}
