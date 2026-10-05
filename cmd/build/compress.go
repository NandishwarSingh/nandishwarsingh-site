package main

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"errors"
	"io"
	"os/exec"
)

var dictionaryBrotliMagic = []byte{0xff, 0x44, 0x43, 0x42}

type compressed struct {
	br  []byte
	gz  []byte
	dcb []byte
}

func compress(data []byte, dictionary string, dictionaryHash [sha256.Size]byte) (compressed, error) {
	var c compressed
	var err error
	if c.br, err = brotli(data, "-q", "11"); err != nil {
		return c, err
	}
	if err := roundTrip(data, c.br, "-d"); err != nil {
		return c, err
	}
	if c.gz, err = gzipBest(data); err != nil {
		return c, err
	}
	r, err := gzip.NewReader(bytes.NewReader(c.gz))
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
	c.dcb = append(append(append([]byte{}, dictionaryBrotliMagic...), dictionaryHash[:]...), diff...)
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

func writeCompressed(file string, c compressed, dictionaryName string) error {
	if err := write(file+".br", c.br); err != nil {
		return err
	}
	if err := write(file+".gz", c.gz); err != nil {
		return err
	}
	if dictionaryName == "" || c.dcb == nil {
		return nil
	}
	return write(file+"."+dictionaryName+".dcb", c.dcb)
}
