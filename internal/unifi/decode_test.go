package unifi

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"encoding/binary"
	"errors"
	"strings"
	"testing"

	"github.com/golang/snappy"
	wire "github.com/jamesbraid/unifi-emu/inform"
)

func TestBoundedDecoder(t *testing.T) {
	mac := [6]byte{2, 1, 2, 3, 4, 5}
	otherMAC := [6]byte{2, 2, 2, 3, 4, 5}
	const payload = `{"_type":"noop"}`
	cbc := makeReply(t, mac, adoptedKey, false, payload)
	gcm := makeReply(t, mac, adoptedKey, true, payload)
	snappyFrame := snappyReply(t, mac, []byte(payload))
	for _, original := range [][]byte{cbc, gcm, snappyFrame} {
		if decoded, err := decodeResponse(original, mac, adoptedKey, false); err != nil || string(decoded) != payload {
			t.Fatalf("could not decode fixture: %v", err)
		}
	}
	if decoded, err := decodeResponse(gcm, mac, adoptedKey, true); err != nil || string(decoded) != payload {
		t.Fatalf("could not decode negotiated GCM fixture: %v", err)
	}
	for _, test := range []struct {
		name  string
		frame []byte
	}{
		{"short header", cbc[:headerLen-1]},
		{"unexpected trailing bytes", append(bytes.Clone(cbc), 0)},
		{"oversized wire packet", make([]byte, maxFrameBytes+1)},
		{"wrong MAC", makeReply(t, otherMAC, adoptedKey, false, payload)},
		{"invalid GCM tag", tamper(gcm, len(gcm)-1)},
		{"wrong payload version", tamper(cbc, 35)},
		{"cleartext frame", tamper(cbc, 15)},
		{"oversized zlib payload", makeReply(t, mac, adoptedKey, false, strings.Repeat("x", maxJSONBytes+1))},
		{"oversized Snappy payload", snappyReply(t, mac, bytes.Repeat([]byte{'x'}, maxJSONBytes+1))},
	} {
		t.Run(test.name, func(t *testing.T) {
			if decoded, err := decodeResponse(test.frame, mac, adoptedKey, false); decoded != nil || !errors.Is(err, errFrame) {
				t.Fatalf("invalid frame was not rejected: %v", err)
			}
		})
	}
}

func snappyReply(t *testing.T, mac [6]byte, payload []byte) []byte {
	t.Helper()
	compressed := snappy.Encode(nil, payload)
	pad := aes.BlockSize - len(compressed)%aes.BlockSize
	plain := append(compressed, bytes.Repeat([]byte{byte(pad)}, pad)...)
	frame := make([]byte, headerLen+len(plain))
	copy(frame[:4], "TNBU")
	binary.BigEndian.PutUint32(frame[4:8], 1)
	copy(frame[8:14], mac[:])
	binary.BigEndian.PutUint16(frame[14:16], flagEncrypted|flagSnappy)
	binary.BigEndian.PutUint32(frame[32:36], 1)
	binary.BigEndian.PutUint32(frame[36:40], uint32(len(plain)))
	key, err := wire.ParseKey(adoptedKey)
	if err != nil {
		t.Fatal(err)
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		t.Fatal(err)
	}
	cipher.NewCBCEncrypter(block, frame[16:32]).CryptBlocks(frame[headerLen:], plain)
	return frame
}

func tamper(frame []byte, offset int) []byte {
	clone := bytes.Clone(frame)
	clone[offset] ^= 1
	return clone
}
