// Package jpeg16 is the standard library's JPEG decoder (image/jpeg, Go
// 1.27.4) with a progressive file's coefficients kept as int16 rather
// than int32 between scans, as libjpeg keeps them: a progressive JPEG
// then takes 2 bytes a sample for them instead of 4. Its output matches
// image/jpeg's; a file whose coefficients don't fit in 16 bits, which no
// 8-bit JPEG has, is refused.
//
// It's a copy rather than a dependency because nothing in the standard
// library or golang.org/x decodes progressive JPEGs in less memory. The
// changes are in scan.go (block16, widen, narrow and their callers;
// maxScanPasses, which refuses a file whose scans would go over its
// blocks more times than any encoder's do, as libjpeg's scan limit does),
// reader.go (no format registration, no image/internal import, the
// decoder's scanned count) and dct.go (no forward DCT, which only the
// encoder uses). The copy is under Go's licence, in LICENSE.
//
// TestUpstreamUnchanged fails when the Go that runs the tests has a
// different image/jpeg, so bumping Go (decision "Go 1.27") shows when the
// copy needs redoing, security fixes included. To redo it, diff the Go
// release named above's src/image/jpeg against the new one's (under `go
// env GOROOT`), make the same changes here, keep the #nosec lines gosec
// needs, and update the hashes and the version. The equality tests and
// FuzzDecode then show whether it still decodes as image/jpeg does.
package jpeg16
