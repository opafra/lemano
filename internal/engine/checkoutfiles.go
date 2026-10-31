// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package engine

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/opafra/lemano/internal/discovery"
	"github.com/opafra/lemano/internal/store"
)

// The Checkout kind keeps, for the next pass, the blob id of each tracked
// file it hashed with the file's metadata (checkout-files): the next pass
// hashes again only the files whose metadata changed. The engine keeps
// what the step printed in the store, sealed, and sends it back on the
// step's standard input.
const (
	checkoutKind      = "Checkout"
	checkoutFilesData = "checkout-files"
	// checkoutFilesLimit bounds the table, uncompressed.
	checkoutFilesLimit = 64 << 20
)

// checkoutInput returns the lines the Checkout step kept in the target's
// latest pass that read it; none when there are none or they cannot be
// read, and the step then hashes what it must.
func (p *pass) checkoutInput(ctx context.Context) ([]string, error) {
	table, err := p.e.store.CheckoutFiles(ctx, p.target.Name)
	if errors.Is(err, store.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	zr, err := gzip.NewReader(bytes.NewReader(table))
	if err != nil {
		return nil, fmt.Errorf("checkout files table: %w: %w", store.ErrCorrupt, err)
	}
	plain, err := io.ReadAll(io.LimitReader(zr, checkoutFilesLimit+1))
	if err != nil || len(plain) > checkoutFilesLimit {
		return nil, fmt.Errorf("checkout files table: %w", store.ErrCorrupt)
	}
	return checkoutLines(plain), nil
}

// checkoutLines splits what the step printed into its S and B lines.
func checkoutLines(b []byte) []string {
	var out []string
	for l := range strings.SplitSeq(string(b), "\n") {
		if (strings.HasPrefix(l, "S\t") || strings.HasPrefix(l, "B\t")) && !strings.ContainsAny(l, "\x00\r") {
			out = append(out, l)
		}
	}
	return out
}

// keepCheckoutFiles writes what the Checkout step printed for the next
// pass, once it read the host: nothing printed (no checkout left) keeps
// an empty table. A pass whose Checkout step failed keeps the previous
// table.
func (p *pass) keepCheckoutFiles(ctx context.Context, doc *discovery.Document) error {
	if doc.Coverage == nil || !slices.Contains(doc.Coverage.KindsRead, checkoutKind) {
		return nil
	}
	lines := checkoutLines(doc.Data[checkoutFilesData])
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	for _, l := range lines {
		_, _ = io.WriteString(zw, l+"\n")
	}
	if err := zw.Close(); err != nil {
		return err
	}
	return p.e.store.PutCheckoutFiles(ctx, p.target.Name, buf.Bytes())
}
