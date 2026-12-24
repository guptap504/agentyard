package library

import (
	"bytes"
	"crypto/sha256"
	"debug/macho"
	"encoding/binary"
	"encoding/hex"
	"errors"
)

// Unsigned is the SHA-256 of a macOS library without its code signature,
// which stays the same as codesign signs it again: of goarch's part in a
// universal file (agentyard).
func Unsigned(b []byte, goarch string) (string, error) {
	if fat, err := macho.NewFatFile(bytes.NewReader(b)); err == nil {
		cpu := macho.CpuArm64
		if goarch == "amd64" {
			cpu = macho.CpuAmd64
		}
		whole := b
		b = nil
		for _, a := range fat.Arches {
			if end := uint64(a.Offset) + uint64(a.Size); a.Cpu == cpu && end <= uint64(len(whole)) {
				b = whole[a.Offset:end]
			}
		}
	}
	f, err := macho.NewFile(bytes.NewReader(b))
	if err != nil {
		return "", err
	}
	if f.Magic != macho.Magic64 {
		return "", errors.New("not a 64-bit library")
	}
	const (
		header        = 32
		segment64     = 0x19
		codeSignature = 0x1d
	)
	le := binary.LittleEndian
	b = bytes.Clone(b)
	end := header + int(f.Cmdsz)
	if end > len(b) {
		return "", errors.New("cut short")
	}
	for off := header; off+8 <= end; {
		cmd, size := le.Uint32(b[off:]), int(le.Uint32(b[off+4:]))
		switch {
		case size < 8 || off+size > end:
			return "", errors.New("malformed load commands")
		case cmd == segment64 && bytes.HasPrefix(b[off+8:], []byte("__LINKEDIT\x00")) && size >= 56:
			clear(b[off+32 : off+40]) // vmsize, and filesize: the signature is in it
			clear(b[off+48 : off+56])
		case cmd == codeSignature:
			at := int(le.Uint32(b[off+8:]))
			if off+size != end || at < end || at > len(b) {
				return "", errors.New("a signature in an odd place")
			}
			clear(b[off:end])
			le.PutUint32(b[16:], f.Ncmd-1)
			le.PutUint32(b[20:], f.Cmdsz-uint32(size))
			b = b[:at]
		}
		off += size
	}
	for len(b)%16 != 0 { // where codesign puts a first signature
		b = append(b, 0)
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:]), nil
}
