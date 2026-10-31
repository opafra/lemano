// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package discovery

import (
	"bytes"
	"sort"
	"strconv"
	"strings"
)

// MergeStreams joins the record streams of scripts that read parts of one
// pass at the same time (the facts step, then each kind's step, each in a
// script of its own) into the stream one script reading them in that
// order would have printed: the first stream's header, every stream's
// records in the order given, and a footer counting them all, with the
// latest end time.
//
// A stream that is not whole (no header, no footer, or a footer whose
// counts differ from its records) leaves the merged stream without its
// footer, so that reading it reports the stream as cut short and the pass
// as partial, as a single script cut short would.
func MergeStreams(streams [][]byte) []byte {
	var (
		out    bytes.Buffer
		counts = map[byte]int64{}
		ended  string
		whole  = len(streams) > 0
	)
	for i, s := range streams {
		lines := bytes.Split(bytes.TrimSuffix(s, []byte("\n")), []byte("\n"))
		if len(s) == 0 || len(lines) < 2 || !bytes.HasPrefix(lines[0], []byte("H\t")) {
			whole = false
			// Keep what arrived, without a header of its own past the
			// first stream.
			for _, l := range lines {
				if len(l) > 0 && !bytes.HasPrefix(l, []byte("H\t")) {
					out.Write(l)
					out.WriteByte('\n')
				}
			}
			continue
		}
		if i == 0 || out.Len() == 0 {
			out.Write(lines[0])
			out.WriteByte('\n')
		}
		last := lines[len(lines)-1]
		body := lines[1:]
		footer, ok := parseFooterLine(last)
		if ok {
			body = lines[1 : len(lines)-1]
		} else {
			whole = false
		}
		got := map[byte]int64{}
		for _, l := range body {
			if len(l) == 0 {
				continue
			}
			got[l[0]]++
			out.Write(l)
			out.WriteByte('\n')
		}
		if !ok {
			continue
		}
		for t, n := range footer.counts {
			if t == 'H' {
				continue
			}
			if got[t] != n {
				whole = false
			}
			counts[t] += n
		}
		for t, n := range got {
			if footer.counts[t] != n {
				whole = false
			}
		}
		if footer.ended > ended {
			ended = footer.ended
		}
	}
	if !whole {
		return out.Bytes()
	}
	types := make([]string, 0, len(counts)+1)
	types = append(types, "H=1")
	keys := make([]int, 0, len(counts))
	for t, n := range counts {
		if n > 0 {
			keys = append(keys, int(t))
		}
	}
	sort.Ints(keys)
	for _, t := range keys {
		types = append(types, string(rune(t))+"="+strconv.FormatInt(counts[byte(t)], 10))
	}
	out.WriteString("Z\t" + strings.Join(types, ",") + "\t" + ended + "\n")
	return out.Bytes()
}

type footerLine struct {
	counts map[byte]int64
	ended  string
}

// parseFooterLine reads a Z record: "Z", the counts as TYPE=N pairs
// separated by commas, and the end time.
func parseFooterLine(l []byte) (footerLine, bool) {
	f := strings.Split(string(l), "\t")
	if len(f) != 3 || f[0] != "Z" {
		return footerLine{}, false
	}
	fl := footerLine{counts: map[byte]int64{}, ended: f[2]}
	if f[1] == "" {
		return fl, true
	}
	for pair := range strings.SplitSeq(f[1], ",") {
		k, v, ok := strings.Cut(pair, "=")
		if !ok || len(k) != 1 {
			return footerLine{}, false
		}
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil || n < 0 {
			return footerLine{}, false
		}
		fl.counts[k[0]] = n
	}
	return fl, true
}
