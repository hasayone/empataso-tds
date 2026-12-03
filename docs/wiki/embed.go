// Package wiki holds the tracker wiki compiled into the admin process.
// The assistant builds a search index in memory. The files are not copied onto the data volume.
package wiki

import "embed"

// FS is every markdown page of the wiki, as shipped with the admin binary.
//
//go:embed *.md
var FS embed.FS
