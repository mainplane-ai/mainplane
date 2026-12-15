package mesh

import "os"

// chown does nothing: on Windows the new file inherits its ACL from its
// directory.
func chown(string, os.FileInfo) error { return nil }
