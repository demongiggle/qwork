package migration

import "os"

// Metadata files themselves are flushed before same-directory replacement.
// Windows does not expose POSIX directory fsync through os.File.Sync.
func syncDir(_ *os.Root) error { return nil }
