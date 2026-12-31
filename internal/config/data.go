package config

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"

	"gopkg.in/yaml.v3"
)

// ReadData reads a YAML file from the config directory. A missing file leaves value unchanged.
func ReadData(name string, value any) error {
	data, err := os.ReadFile(filepath.Join(Dir(), name))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	return yaml.Unmarshal(data, value)
}

// WriteData writes a YAML file to the config directory.
func WriteData(name string, value any) error {
	data, err := yaml.Marshal(value)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(Dir(), 0700); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(Dir(), name), data, 0600)
}
