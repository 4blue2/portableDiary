// Package web holds the user interface, embedded into the program.
package web

import "embed"

//go:embed *.html *.js *.css *.svg fonts
var Files embed.FS
