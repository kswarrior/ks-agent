package browser

import (
	"os"
	"path/filepath"
)

func filepathJoinForTest(base, name string) (string, error) {
	return filepath.Join(base, name), nil
}

func writeFileForTest(path, content string) error {
	return os.WriteFile(path, []byte(content), 0o644)
}
