package tools

import (
	"fmt"
	"io/fs"
	"strings"
)

// Keep directory traversal under the same checked roots used by read.
// OpenRoot requires a directory, so listing a FIFO cannot block on a writer.
func (r *Registry) listDirectory(path string, offset, limit int) (string, error) {
	if offset < 1 || limit < 1 {
		return "", fmt.Errorf("offset and limit must be positive")
	}
	switch path {
	case "":
		path = "."
	case "$TMPDIR", "$TMPDIR/":
		path = "$TMPDIR/."
	case "$QWORK_TOOLS_DIR", "$QWORK_TOOLS_DIR/":
		path = "$QWORK_TOOLS_DIR/."
	}
	root, name, err := r.openPath(path)
	if err != nil {
		return "", err
	}
	defer root.Close()
	dir, err := root.OpenRoot(name)
	if err != nil {
		return "", err
	}
	defer dir.Close()
	entries, err := fs.ReadDir(dir.FS(), ".")
	if err != nil {
		return "", err
	}
	if len(entries) == 0 && offset == 1 {
		return "Empty directory.", nil
	}
	if offset > len(entries) {
		return "", fmt.Errorf("offset %d beyond %d entries", offset, len(entries))
	}

	var out strings.Builder
	start := offset - 1
	for i, entry := range entries[start:] {
		kind := "file"
		switch {
		case entry.Type()&fs.ModeSymlink != 0:
			kind = "symlink"
		case entry.IsDir():
			kind = "directory"
		case !entry.Type().IsRegular():
			kind = "special"
		}
		// Quote names so control characters cannot introduce extra rows.
		line := fmt.Sprintf("%s\t%q\n", kind, entry.Name())
		if i >= min(limit, 200) || out.Len()+len(line) > maxOutput-100 {
			fmt.Fprintf(&out, "More entries available. Continue with offset=%d.", offset+i)
			break
		}
		out.WriteString(line)
	}
	return out.String(), nil
}
