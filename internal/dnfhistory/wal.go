// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package dnfhistory

import (
	"encoding/binary"
	"errors"
	"fmt"
)

// The write-ahead log format, as SQLite's file format documentation
// describes it.
const (
	walHeaderSize      = 32
	walFrameHeaderSize = 24
	walMagicLE         = 0x377f0682
	walMagicBE         = 0x377f0683
	dbHeaderSize       = 100
)

// ErrCorrupt is returned for a database or log that is not in the format
// SQLite writes.
var ErrCorrupt = errors.New("not a valid SQLite database")

// replayWAL returns the database image that main and its write-ahead log
// together describe: the committed frames of the log written over the
// main file's pages, in order, and the image cut or grown to the size the
// last commit gives. Frames after the last commit, frames whose salt or
// checksum does not match (leftovers of a log already checkpointed) and
// everything after the first such frame are ignored, as SQLite ignores
// them. The image is marked as a database in rollback-journal mode, so
// that it can be opened without its log. main is not changed.
func replayWAL(main, wal []byte) ([]byte, error) {
	if len(main) < dbHeaderSize || string(main[:16]) != "SQLite format 3\x00" {
		return nil, fmt.Errorf("%w: bad header", ErrCorrupt)
	}
	pageSize := dbPageSize(main)
	if pageSize == 0 {
		return nil, fmt.Errorf("%w: bad page size", ErrCorrupt)
	}
	img := append([]byte(nil), main...)
	if len(wal) >= walHeaderSize {
		var err error
		if img, err = applyFrames(img, wal, pageSize); err != nil {
			return nil, err
		}
	}
	if len(img) < dbHeaderSize {
		return nil, fmt.Errorf("%w: the database is shorter than its header", ErrCorrupt)
	}
	// Bytes 18 and 19 are the read and write versions: 2 for WAL mode, 1
	// for a rollback journal.
	img[18], img[19] = 1, 1
	return img, nil
}

// dbPageSize reads the page size from a database header: a power of two
// from 512 to 32768, or 1 meaning 65536. It returns 0 for any other value.
func dbPageSize(main []byte) int {
	v := int(binary.BigEndian.Uint16(main[16:18]))
	if v == 1 {
		return 65536
	}
	if v < 512 || v > 32768 || v&(v-1) != 0 {
		return 0
	}
	return v
}

// applyFrames writes the committed frames of wal over img.
func applyFrames(img, wal []byte, pageSize int) ([]byte, error) {
	magic := binary.BigEndian.Uint32(wal[0:4])
	var order binary.ByteOrder
	switch magic {
	case walMagicLE:
		order = binary.LittleEndian
	case walMagicBE:
		order = binary.BigEndian
	default:
		// Not a log SQLite would read: SQLite ignores it the same way.
		return img, nil
	}
	if int(binary.BigEndian.Uint32(wal[8:12])) != pageSize {
		// A log of another page size than the database's is not used.
		return img, nil
	}
	s0, s1 := walChecksum(order, wal[:24], 0, 0)
	if s0 != binary.BigEndian.Uint32(wal[24:28]) || s1 != binary.BigEndian.Uint32(wal[28:32]) {
		return img, nil
	}
	salt1, salt2 := binary.BigEndian.Uint32(wal[16:20]), binary.BigEndian.Uint32(wal[20:24])

	type frame struct {
		page uint32
		data []byte
	}
	var (
		pending   []frame
		committed []frame
		dbPages   uint32
	)
	frameSize := walFrameHeaderSize + pageSize
	for off := walHeaderSize; off+frameSize <= len(wal); off += frameSize {
		h := wal[off : off+walFrameHeaderSize]
		if binary.BigEndian.Uint32(h[8:12]) != salt1 || binary.BigEndian.Uint32(h[12:16]) != salt2 {
			break
		}
		data := wal[off+walFrameHeaderSize : off+frameSize]
		s0, s1 = walChecksum(order, h[:8], s0, s1)
		s0, s1 = walChecksum(order, data, s0, s1)
		if s0 != binary.BigEndian.Uint32(h[16:20]) || s1 != binary.BigEndian.Uint32(h[20:24]) {
			break
		}
		page := binary.BigEndian.Uint32(h[0:4])
		if page == 0 {
			break
		}
		pending = append(pending, frame{page: page, data: data})
		if size := binary.BigEndian.Uint32(h[4:8]); size != 0 {
			committed = append(committed, pending...)
			pending = pending[:0]
			dbPages = size
		}
	}
	if len(committed) == 0 {
		return img, nil
	}
	// The size a database may reach here is bounded by the log the caller
	// accepted: each page it names is in the log.
	maxPages := len(img)/pageSize + len(committed)
	if int(dbPages) > maxPages {
		return nil, fmt.Errorf("%w: the log gives a database of %d pages from %d", ErrCorrupt, dbPages, maxPages)
	}
	want := int(dbPages) * pageSize
	if len(img) < want {
		img = append(img, make([]byte, want-len(img))...)
	}
	for _, f := range committed {
		if int(f.page) > maxPages {
			return nil, fmt.Errorf("%w: a log frame names page %d", ErrCorrupt, f.page)
		}
		off := int(f.page-1) * pageSize
		if off+pageSize > len(img) {
			img = append(img, make([]byte, off+pageSize-len(img))...)
		}
		copy(img[off:off+pageSize], f.data)
	}
	return img[:want], nil
}

// walChecksum continues SQLite's log checksum over b, whose length is a
// multiple of 8, from s0 and s1.
func walChecksum(order binary.ByteOrder, b []byte, s0, s1 uint32) (uint32, uint32) {
	for i := 0; i+8 <= len(b); i += 8 {
		s0 += order.Uint32(b[i:]) + s1
		s1 += order.Uint32(b[i+4:]) + s0
	}
	return s0, s1
}
