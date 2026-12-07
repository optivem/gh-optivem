package stacklock

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// Owner is the persistent record of which checkout and systems.yaml started a
// stack. Unlike the lock (held only while a command runs) it outlives the
// command: it is written by `system start` and cleared by `stop` / `clean`, so
// a second checkout cannot start over a stack that is still up.
type Owner struct {
	CheckoutRoot string    `json:"checkoutRoot"`
	SystemsPath  string    `json:"systemsPath"`
	Started      time.Time `json:"started"`
}

// Same reports whether other is the same owner: the same checkout root and the
// same systems.yaml path (compared case-insensitively on Windows).
func (o Owner) Same(other Owner) bool {
	return samePath(o.CheckoutRoot, other.CheckoutRoot) && samePath(o.SystemsPath, other.SystemsPath)
}

func samePath(a, b string) bool {
	a, b = filepath.Clean(a), filepath.Clean(b)
	if runtime.GOOS == "windows" {
		return strings.EqualFold(a, b)
	}
	return a == b
}

// Describe names the owner for messages.
func (o Owner) Describe() string {
	return fmt.Sprintf("checkout %s (systems config %s) since %s", o.CheckoutRoot, o.SystemsPath, o.Started.Local().Format("2006-01-02 15:04:05"))
}

// OwnerPath returns the owner record path for a stack key under dir.
func OwnerPath(dir, key string) string {
	return filepath.Join(dir, unsafeKey.ReplaceAllString(key, "_")+".owner.json")
}

// ReadOwner returns the owner record of a stack; ok is false when there is none.
// An unreadable record is an error (naming the file), not "no owner".
func ReadOwner(dir, key string) (Owner, bool, error) {
	path := OwnerPath(dir, key)
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return Owner{}, false, nil
	}
	if err != nil {
		return Owner{}, false, fmt.Errorf("read owner record %s: %w", path, err)
	}
	var o Owner
	if err := json.Unmarshal(data, &o); err != nil || o.CheckoutRoot == "" {
		return Owner{}, false, fmt.Errorf("owner record %s is unreadable (delete it if no stack of that project is running): %v", path, err)
	}
	return o, true, nil
}

// WriteOwner records o as the owner of the stack.
func WriteOwner(dir, key string, o Owner) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("create stack dir %s: %w", dir, err)
	}
	return writeJSON(OwnerPath(dir, key), o)
}

// RemoveOwner deletes the owner record of the stack (none is not an error).
func RemoveOwner(dir, key string) error {
	err := os.Remove(OwnerPath(dir, key))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("remove owner record: %w", err)
	}
	return nil
}
