package unifi

// Bounded adaptation of unifi-emu's inform/packet.go and inform/crypto.go at
// aba02353ca21efb9bbd94933882db9654a4047fe. See THIRD_PARTY_NOTICES.

import (
	"bytes"
	"compress/zlib"
	"crypto/aes"
	"crypto/cipher"
	"encoding/binary"
	"errors"
	"io"

	"github.com/golang/snappy"
	wire "github.com/jamesbraid/unifi-emu/inform"
)

const (
	headerLen     = 40
	maxFrameBytes = 1 << 20
	maxJSONBytes  = 4 << 20

	flagEncrypted = 1 << 0
	flagZlib      = 1 << 1
	flagSnappy    = 1 << 2
	flagGCM       = 1 << 3
)

var errFrame = errors.New("invalid or oversized inform frame")

func decodeResponse(frame []byte, mac [6]byte, key string, requireGCM bool) ([]byte, error) {
	if len(frame) < headerLen || len(frame) > maxFrameBytes || string(frame[:4]) != "TNBU" ||
		binary.BigEndian.Uint32(frame[4:8]) != 1 || binary.BigEndian.Uint32(frame[32:36]) != 1 ||
		binary.BigEndian.Uint32(frame[36:40]) != uint32(len(frame)-headerLen) ||
		!bytes.Equal(frame[8:14], mac[:]) {
		return nil, errFrame
	}
	flags := binary.BigEndian.Uint16(frame[14:16])
	if flags&flagEncrypted == 0 || flags & ^uint16(flagEncrypted|flagZlib|flagSnappy|flagGCM) != 0 ||
		flags&(flagZlib|flagSnappy) == flagZlib|flagSnappy || requireGCM && flags&flagGCM == 0 {
		return nil, errFrame
	}
	keyBytes, err := wire.ParseKey(key)
	if err != nil {
		return nil, errFrame
	}
	block, err := aes.NewCipher(keyBytes)
	if err != nil {
		return nil, errFrame
	}
	body := frame[headerLen:]
	iv := frame[16:32]
	if flags&flagGCM != 0 {
		gcm, err := cipher.NewGCMWithNonceSize(block, len(iv))
		if err != nil {
			return nil, errFrame
		}
		body, err = gcm.Open(nil, iv, body, frame[:headerLen])
		if err != nil {
			return nil, errFrame
		}
	} else {
		body, err = decryptCBC(block, iv, body)
		if err != nil {
			return nil, err
		}
	}
	return expand(body, flags)
}

func decryptCBC(block cipher.Block, iv, ciphertext []byte) ([]byte, error) {
	if len(ciphertext) == 0 || len(ciphertext)%aes.BlockSize != 0 {
		return nil, errFrame
	}
	plain := make([]byte, len(ciphertext))
	cipher.NewCBCDecrypter(block, iv).CryptBlocks(plain, ciphertext)
	pad := int(plain[len(plain)-1])
	if pad < 1 || pad > aes.BlockSize {
		return nil, errFrame
	}
	for _, value := range plain[len(plain)-pad:] {
		if int(value) != pad {
			return nil, errFrame
		}
	}
	return plain[:len(plain)-pad], nil
}

func expand(body []byte, flags uint16) ([]byte, error) {
	switch {
	case flags&flagZlib != 0:
		reader, err := zlib.NewReader(bytes.NewReader(body))
		if err != nil {
			return nil, errFrame
		}
		defer reader.Close()
		plain, err := io.ReadAll(io.LimitReader(reader, maxJSONBytes+1))
		if err != nil || len(plain) > maxJSONBytes {
			return nil, errFrame
		}
		return plain, nil
	case flags&flagSnappy != 0:
		size, err := snappy.DecodedLen(body)
		if err != nil || size > maxJSONBytes {
			return nil, errFrame
		}
		plain, err := snappy.Decode(nil, body)
		if err != nil {
			return nil, errFrame
		}
		return plain, nil
	default:
		return body, nil
	}
}
