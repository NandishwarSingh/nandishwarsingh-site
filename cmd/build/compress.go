package main

import (
	"crypto/sha256"

	"site/internal/pagekit"
)

type compressed struct {
	br  []byte
	gz  []byte
	dcb []byte
}

func compress(data []byte, dictionary string, dictionaryHash [sha256.Size]byte) (compressed, error) {
	c, err := pagekit.Compress(data, dictionary, dictionaryHash)
	return compressed{br: c.Br, gz: c.Gz, dcb: c.Dcb}, err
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
