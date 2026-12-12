package agentclient

import (
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"hash"
	"io"
	"math"
)

// Same 32 MiB stored-log budget. The existing stream-reader's 64 MiB
// decoded ceiling is a refusal guard, never an allowance to retain raw copies.
const jointGCDecodedLimit = 64 << 20
const jointGCSegmentLimit = 4 << 20

type jointCompressedSegment struct {
	RawOffset    int64  `json:"raw_offset"`
	RawBytes     int64  `json:"raw_bytes"`
	StoredOffset int64  `json:"stored_offset"`
	StoredBytes  int64  `json:"stored_bytes"`
	RawSHA256    string `json:"raw_sha256"`
	StoredSHA256 string `json:"stored_sha256"`
}

type jointCompressedReceipt struct {
	Encoding     string                   `json:"encoding"`
	RawLimit     int64                    `json:"raw_limit_bytes"`
	PartLimit    int64                    `json:"segment_raw_limit_bytes"`
	ReadBytes    int64                    `json:"read_bytes"`
	RawBytes     int64                    `json:"raw_bytes"`
	RawSHA256    string                   `json:"raw_sha256"`
	StoredSHA256 string                   `json:"stored_sha256"`
	Complete     bool                     `json:"complete"`
	Segments     []jointCompressedSegment `json:"segments"`
}

type jointCompressedLog struct {
	p                                                 *jointProcessLog
	zip                                               *gzip.Writer
	rawHash, storedHash, partRawHash, partStoredHash  hash.Hash
	read, raw, partRaw, partRawStart, partStoredStart int64
	segments                                          []jointCompressedSegment
	failure                                           error
}

func newJointCompressedLog(p *jointProcessLog) *jointCompressedLog {
	return &jointCompressedLog{p: p, rawHash: sha256.New(), storedHash: sha256.New()}
}

func (c *jointCompressedLog) fail(err error) {
	if c.failure == nil {
		c.failure = err
		c.p.errors++
	}
}

// Called only under jointProcessLog.mu. No queue, retained raw buffer or new
// goroutine: the pre-existing exec pipe copier owns backpressure and deadlines.
func (c *jointCompressedLog) write(data []byte) {
	if int64(len(data)) > math.MaxInt64-c.read {
		c.fail(errors.New("GC input counter overflow"))
		return
	}
	c.read += int64(len(data))
	if c.p.closed {
		c.fail(errors.New("GC write after close"))
		return
	}
	if c.failure != nil {
		c.p.discarded += int64(len(data))
		return
	}
	if c.read > jointGCDecodedLimit {
		c.p.discarded += int64(len(data))
		c.fail(errors.New("GC decoded budget exceeded"))
		return
	}
	for len(data) > 0 {
		if c.zip == nil {
			c.partRawStart, c.partStoredStart, c.partRaw = c.raw, c.p.written, 0
			c.partRawHash, c.partStoredHash = sha256.New(), sha256.New()
			var err error
			c.zip, err = gzip.NewWriterLevel(jointArchiveSink{c}, gzip.BestSpeed)
			if err != nil {
				c.fail(err)
				c.p.discarded += int64(len(data))
				return
			}
		}
		piece := data[:min(len(data), int(jointGCSegmentLimit-c.partRaw))]
		n, err := c.zip.Write(piece)
		c.rawHash.Write(piece[:n])
		c.partRawHash.Write(piece[:n])
		c.raw += int64(n)
		c.partRaw += int64(n)
		data = data[n:]
		if err != nil || n != len(piece) {
			if err == nil {
				err = io.ErrShortWrite
			}
			c.fail(err)
			c.p.discarded += int64(len(data))
			return
		}
		if c.partRaw == jointGCSegmentLimit {
			if err := c.closePart(); err != nil {
				c.fail(err)
				c.p.discarded += int64(len(data))
				return
			}
		}
	}
}

type jointArchiveSink struct{ c *jointCompressedLog }

func (s jointArchiveSink) Write(data []byte) (int, error) {
	c := s.c
	if int64(len(data)) > c.p.limit-c.p.written {
		return 0, errors.New("GC stored budget exceeded")
	}
	n, err := c.p.file.Write(data)
	c.p.written += int64(n)
	c.storedHash.Write(data[:n])
	c.partStoredHash.Write(data[:n])
	if err == nil && n != len(data) {
		err = io.ErrShortWrite
	}
	return n, err
}

func (c *jointCompressedLog) closePart() error {
	if c.zip == nil {
		return nil
	}
	err := c.zip.Close()
	c.zip = nil
	if err != nil {
		return err
	}
	c.segments = append(c.segments, jointCompressedSegment{RawOffset: c.partRawStart, RawBytes: c.partRaw, StoredOffset: c.partStoredStart, StoredBytes: c.p.written - c.partStoredStart, RawSHA256: hex.EncodeToString(c.partRawHash.Sum(nil)), StoredSHA256: hex.EncodeToString(c.partStoredHash.Sum(nil))})
	return nil
}

func (c *jointCompressedLog) finish() error {
	if c.failure == nil {
		if err := c.closePart(); err != nil {
			c.fail(err)
		}
	}
	return c.failure
}

func (c *jointCompressedLog) receipt() *jointCompressedReceipt {
	return &jointCompressedReceipt{Encoding: "gzip-members", RawLimit: jointGCDecodedLimit, PartLimit: jointGCSegmentLimit, ReadBytes: c.read, RawBytes: c.raw, RawSHA256: hex.EncodeToString(c.rawHash.Sum(nil)), StoredSHA256: hex.EncodeToString(c.storedHash.Sum(nil)), Complete: c.p.closed && c.failure == nil && c.p.errors == 0 && c.p.discarded == 0 && c.read == c.raw && c.raw > 0, Segments: c.segments}
}
