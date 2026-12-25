// Package fingers carries the finished page and its fonts inside the program.
package fingers

import "embed"

//go:embed index.html page/*.woff2
var Files embed.FS
