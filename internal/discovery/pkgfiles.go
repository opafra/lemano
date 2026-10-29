// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package discovery

import (
	"context"
	_ "embed"
	"errors"
	"io"
	"strings"
	"time"

	"github.com/opafra/lemano/internal/wire"
)

//go:embed pkgfiles.sh
var packageFilesStep string

// The names under which the package files script sends its list.
const (
	packageFilesText = "pkgfiles"
	packageFilesGzip = "pkgfiles+gzip"
)

// PackageFilesScript returns the script that lists the files the
// installed packages own, with their metadata (pkgfiles.sh).
func PackageFilesScript(passID, helpers string, stepTimeout time.Duration) ([]byte, error) {
	if !validPassID(passID) {
		return nil, errors.New("pass ID must be 1 to 128 ASCII letters, digits, '.', '_' or '-'")
	}
	var b strings.Builder
	if err := writePreamble(&b, passID, helpers, stepTimeout); err != nil {
		return nil, err
	}
	b.WriteString(frame)
	b.WriteString("\nlemano_header\n{\n")
	b.WriteString(packageFilesStep)
	b.WriteString("\n} </dev/null | lemano_footer\n")
	return []byte(b.String()), nil
}

// PackageFiles is what the package files script sent.
type PackageFiles struct {
	// List is the listing, uncompressed; nil when none was received.
	List []byte
	// Errors are the script's errors.
	Errors []Error
	// Whole reports that the stream ended with its footer.
	Whole bool
}

// ReadPackageFiles reads the stream of the package files script,
// accepting a listing of up to limit bytes once uncompressed.
func ReadPackageFiles(ctx context.Context, r io.Reader, passID string, limit int64) (*PackageFiles, error) {
	got, err := ReadContent(ctx, r, passID, map[string]int64{packageFilesText: limit, packageFilesGzip: limit}, wire.Limits{})
	if err != nil {
		return nil, err
	}
	out := &PackageFiles{Errors: got.Errors, Whole: got.Whole}
	if b, ok := got.Files[packageFilesGzip]; ok {
		plain, err := gunzip(b, limit)
		if err != nil {
			out.Errors = append(out.Errors, Error{Kind: ContentKind, Scope: "packages", Message: err.Error()})
			return out, nil
		}
		out.List = plain
	} else if b, ok := got.Files[packageFilesText]; ok {
		out.List = b
	}
	return out, nil
}
