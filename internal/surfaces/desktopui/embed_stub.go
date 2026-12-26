//go:build !desktop

package desktopui

import (
	"errors"
	"io/fs"
)

// FS is unavailable unless built with the desktop build tag (see make desktop).
func FS() (fs.FS, error) {
	return nil, errors.New("desktop UI not embedded: run `make desktop` to build the desktop binary")
}
