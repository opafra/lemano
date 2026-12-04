// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package discovery

import (
	"context"
	_ "embed"
	"errors"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/opafra/lemano/internal/wire"
)

// EvidenceKind is the kind of the errors of the evidence script.
const EvidenceKind = "attribution"

//go:embed evidence.sh
var evidenceStep string

// EvidenceSources are the names under which the evidence script sends
// what it read.
var EvidenceSources = []string{
	"clock",
	"apt-history", "apt-history.1",
	"dpkg", "dpkg.1",
	"dnf-rpm", "dnf-rpm.1",
	"journal", "journal-sudo",
	"audit",
}

// EvidenceScript returns the script that reads the host's logs since
// since (by the host's clock) for attribution.
func EvidenceScript(passID, helpers string, stepTimeout time.Duration, since time.Time) ([]byte, error) {
	if !validPassID(passID) {
		return nil, errors.New("pass ID must be 1 to 128 ASCII letters, digits, '.', '_' or '-'")
	}
	var b strings.Builder
	if err := writePreamble(&b, passID, helpers, stepTimeout); err != nil {
		return nil, err
	}
	b.WriteString("LEMANO_EVIDENCE_SINCE=" + strconv.FormatInt(max(since.Unix(), 0), 10) + "\n")
	b.WriteString(frame)
	b.WriteString("\nlemano_header\n{\n")
	b.WriteString(evidenceStep)
	b.WriteString("\n} </dev/null | lemano_footer\n")
	return []byte(b.String()), nil
}

// ReadEvidence reads the stream of the evidence script: the text of each
// source it sent, each up to limit bytes, by source name.
func ReadEvidence(ctx context.Context, r io.Reader, passID string, limit int64) (*Content, error) {
	want := map[string]int64{}
	for _, s := range EvidenceSources {
		want[s] = limit
	}
	return ReadContent(ctx, r, passID, want, wire.Limits{})
}
