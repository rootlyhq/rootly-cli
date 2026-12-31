package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestData(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	value := map[string]string{"kept": "yes"}
	if err := ReadData("x.yaml", &value); err != nil || value["kept"] != "yes" {
		t.Errorf("a missing file: %v, %v", value, err)
	}
	if err := WriteData("x.yaml", map[string]string{"a": "b"}); err != nil {
		t.Fatal(err)
	}
	if err := ReadData("x.yaml", &value); err != nil || value["a"] != "b" {
		t.Errorf("got %v, %v", value, err)
	}

	if err := os.Mkdir(filepath.Join(Dir(), "dir.yaml"), 0o700); err != nil {
		t.Fatal(err)
	}
	if ReadData("dir.yaml", &value) == nil || WriteData("dir.yaml", value) == nil {
		t.Error("used a directory as a file")
	}
	file := filepath.Join(home, "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", file)
	t.Setenv("USERPROFILE", file)
	if WriteData("x.yaml", value) == nil {
		t.Error("wrote below a file")
	}
}
