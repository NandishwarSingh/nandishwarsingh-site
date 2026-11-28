// Package pagekit finishes a built page the way every page on the site is
// served: a SHA-256 proof of work appended as an HTML comment, and Brotli
// and gzip copies (plus a dictionary diff when a dictionary is given), each
// decoded again to prove it round-trips.
package pagekit

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding"
	"errors"
	"io"
	"os/exec"
	"runtime"
	"strconv"
	"sync"
	"sync/atomic"
)

// WithNonce appends the proof-of-work comment to a page.
func WithNonce(body []byte, nonce string) []byte {
	html := append([]byte{}, body...)
	return append(append(append(html, "<!--"...), nonce...), "-->\n"...)
}

// Mine finds a nonce that makes sha256(WithNonce(body, nonce)) start with
// bits zero bits, using every core and the hash's midstate.
func Mine(body []byte, bits int) (string, error) {
	h := sha256.New()
	h.Write(body)
	h.Write([]byte("<!--"))
	midstate, err := h.(encoding.BinaryMarshaler).MarshalBinary()
	if err != nil {
		return "", err
	}
	workers := runtime.NumCPU()
	var found atomic.Bool
	var winner atomic.Uint64
	var wg sync.WaitGroup
	for w := range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			d := sha256.New()
			var tail []byte
			var sum [sha256.Size]byte
			for n := uint64(w); !found.Load(); n += uint64(workers) {
				d.(encoding.BinaryUnmarshaler).UnmarshalBinary(midstate)
				tail = append(strconv.AppendUint(tail[:0], n, 36), "-->\n"...)
				d.Write(tail)
				if ZeroBits([sha256.Size]byte(d.Sum(sum[:0]))) >= bits && found.CompareAndSwap(false, true) {
					winner.Store(n)
				}
			}
		}()
	}
	wg.Wait()
	return strconv.FormatUint(winner.Load(), 36), nil
}

// ZeroBits counts the leading zero bits of a hash.
func ZeroBits(sum [sha256.Size]byte) int {
	n := 0
	for _, b := range sum {
		if b != 0 {
			for b&0x80 == 0 {
				n++
				b <<= 1
			}
			return n
		}
		n += 8
	}
	return n
}

var dictionaryBrotliMagic = []byte{0xff, 0x44, 0x43, 0x42}

// Compressed holds a page's precompressed copies.
type Compressed struct {
	Br, Gz, Dcb []byte
}

// Compress makes the Brotli and gzip copies of data and, with a dictionary
// file, the dictionary-compressed diff (RFC 9842). It needs the brotli CLI.
func Compress(data []byte, dictionary string, dictionaryHash [sha256.Size]byte) (Compressed, error) {
	var c Compressed
	var err error
	if c.Br, err = brotli(data, "-q", "11"); err != nil {
		return c, err
	}
	if err := roundTrip(data, c.Br, "-d"); err != nil {
		return c, err
	}
	if c.Gz, err = gzipBest(data); err != nil {
		return c, err
	}
	r, err := gzip.NewReader(bytes.NewReader(c.Gz))
	if err != nil {
		return c, err
	}
	if back, err := io.ReadAll(r); err != nil || !bytes.Equal(back, data) {
		return c, errors.Join(errors.New("gzip round trip failed"), err)
	}
	if dictionary == "" {
		return c, nil
	}
	diff, err := brotli(data, "-q", "11", "-D", dictionary)
	if err != nil {
		return c, err
	}
	if err := roundTrip(data, diff, "-d", "-D", dictionary); err != nil {
		return c, err
	}
	c.Dcb = append(append(append([]byte{}, dictionaryBrotliMagic...), dictionaryHash[:]...), diff...)
	return c, nil
}

func brotli(data []byte, args ...string) ([]byte, error) {
	cmd := exec.Command("brotli", append(args, "-c")...)
	cmd.Stdin = bytes.NewReader(data)
	out, err := cmd.Output()
	if err != nil {
		return nil, errors.Join(errors.New("brotli "+args[0]+" failed (is the brotli CLI installed?)"), err)
	}
	return out, nil
}

func roundTrip(original, encoded []byte, args ...string) error {
	back, err := brotli(encoded, args...)
	if err != nil {
		return err
	}
	if !bytes.Equal(back, original) {
		return errors.New("brotli round trip produced different bytes")
	}
	return nil
}

func gzipBest(data []byte) ([]byte, error) {
	var buf bytes.Buffer
	w, err := gzip.NewWriterLevel(&buf, gzip.BestCompression)
	if err != nil {
		return nil, err
	}
	if _, err := w.Write(data); err != nil {
		return nil, err
	}
	if err := w.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}
