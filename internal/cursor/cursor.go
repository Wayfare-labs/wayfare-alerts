// Package cursor remembers how far each corridor has been reported.
package cursor

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"
)

// Mark is what has been reported for one corridor.
type Mark struct {
	// Seq is the newest run already looked at.
	Seq int64 `json:"seq"`
	// RecordedAt is when that run was recorded. A different run under the same
	// number means the history was replaced.
	RecordedAt time.Time `json:"recorded_at"`
	// Quiet is set once silence after Seq has been reported.
	Quiet bool `json:"quiet,omitempty"`
}

// Marks is keyed by corridor.
type Marks map[string]Mark

// Load reads marks. A file that does not exist yet has none.
func Load(path string) (marks Marks, err error) {
	raw, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return Marks{}, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(raw, &marks); err != nil {
		return nil, fmt.Errorf("%s is not a state file: %w", path, err)
	}
	if marks == nil {
		return nil, fmt.Errorf("%s is not a state file", path)
	}
	return marks, nil
}

// Save replaces the file in one step, so an interrupted save leaves the old one.
func Save(path string, marks Marks) error {
	raw, err := json.MarshalIndent(marks, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.Write(append(raw, '\n'))
	if err == nil {
		err = tmp.Sync()
	}
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}
