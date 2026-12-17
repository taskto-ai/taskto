package darwinsign

import (
	"bytes"
	"crypto/sha256"
	"debug/macho"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
)

const (
	Identifier = "ai.taskto.node"

	loadCodeSignature  = 0x1d
	superBlobMagic     = 0xfade0cc0
	codeDirectoryMagic = 0xfade0c02
	codeDirectorySlot  = 0
	runtimeFlag        = 0x10000
	hashTypeSHA256     = 2
	sha256Size         = 32
	maxBlobs           = 32
	minDirectoryLength = 40
	codeLimitOffset    = 32
	hashSizeOffset     = 36
	hashTypeOffset     = 37
	pageSizeOffset     = 39
)

var (
	ErrDigest      = errors.New("the program is not the one the signing job verified: its SHA-256 differs")
	ErrNotMachO    = errors.New("the program is not a Mach-O executable")
	ErrNotARM64    = errors.New("the program is not a macOS program for Apple silicon")
	ErrUnsigned    = errors.New("the program carries no code signature")
	ErrBadSigned   = errors.New("the program's code signature is malformed")
	ErrHashes      = errors.New("the program's bytes do not match the hashes in its signature")
	ErrNoRuntime   = errors.New("the program's signature does not carry the hardened runtime")
	ErrIdentifier  = errors.New("the program's signature names another identifier")
	ErrDebuggable  = errors.New("the program is signed with get-task-allow")
	ErrCIBuild     = errors.New("the program is a CI build, which a release never ships")
	debugEntitle   = []byte("com.apple.security.get-task-allow")
	ciBuildMarkers = [][]byte{[]byte("taskto_ci_sip"), []byte("taskto-ci-csrutil")}
)

func Digest(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func Verify(data []byte, wantSHA256 string) error {
	if wantSHA256 == "" || Digest(data) != wantSHA256 {
		return ErrDigest
	}
	file, err := macho.NewFile(bytes.NewReader(data))
	if err != nil {
		return ErrNotMachO
	}
	if file.Cpu != macho.CpuArm64 || file.Type != macho.TypeExec {
		return ErrNotARM64
	}
	offset, size, err := signatureRange(file, uint64(len(data)))
	if err != nil {
		return err
	}
	signature := data[offset : offset+size]
	directory, err := codeDirectory(signature)
	if err != nil {
		return err
	}
	if err := checkHashes(data, offset, directory); err != nil {
		return err
	}
	if err := checkDirectory(directory); err != nil {
		return err
	}
	if bytes.Contains(signature, debugEntitle) {
		return ErrDebuggable
	}
	for _, marker := range ciBuildMarkers {
		if bytes.Contains(data, marker) {
			return ErrCIBuild
		}
	}
	return nil
}

func signatureRange(file *macho.File, length uint64) (uint64, uint64, error) {
	var found [][]byte
	for _, load := range file.Loads {
		raw := load.Raw()
		if len(raw) >= 16 && file.ByteOrder.Uint32(raw) == loadCodeSignature {
			found = append(found, raw)
		}
	}
	if len(found) == 0 {
		return 0, 0, ErrUnsigned
	}
	if len(found) != 1 {
		return 0, 0, ErrBadSigned
	}
	offset, size := uint64(file.ByteOrder.Uint32(found[0][8:])), uint64(file.ByteOrder.Uint32(found[0][12:]))
	if size == 0 || offset > length || size > length-offset {
		return 0, 0, ErrBadSigned
	}
	return offset, size, nil
}

func codeDirectory(signature []byte) ([]byte, error) {
	if len(signature) < 12 || binary.BigEndian.Uint32(signature) != superBlobMagic {
		return nil, ErrBadSigned
	}
	total, count := uint64(binary.BigEndian.Uint32(signature[4:])), binary.BigEndian.Uint32(signature[8:])
	if total > uint64(len(signature)) || count == 0 || count > maxBlobs || 12+uint64(count)*8 > total {
		return nil, ErrBadSigned
	}
	for i := range uint64(count) {
		entry := signature[12+i*8:]
		if binary.BigEndian.Uint32(entry) != codeDirectorySlot {
			continue
		}
		start := uint64(binary.BigEndian.Uint32(entry[4:]))
		if start+8 > total {
			return nil, ErrBadSigned
		}
		blob := signature[start:total]
		length := uint64(binary.BigEndian.Uint32(blob[4:]))
		if binary.BigEndian.Uint32(blob) != codeDirectoryMagic || length < minDirectoryLength || length > uint64(len(blob)) {
			return nil, ErrBadSigned
		}
		return blob[:length], nil
	}
	return nil, ErrBadSigned
}

func checkHashes(data []byte, signatureAt uint64, directory []byte) error {
	hashAt := uint64(binary.BigEndian.Uint32(directory[16:]))
	slots := uint64(binary.BigEndian.Uint32(directory[28:]))
	limit := uint64(binary.BigEndian.Uint32(directory[codeLimitOffset:]))
	if directory[hashTypeOffset] != hashTypeSHA256 || directory[hashSizeOffset] != sha256Size {
		return fmt.Errorf("%w: the page hashes are not SHA-256", ErrBadSigned)
	}
	if limit != signatureAt {
		return fmt.Errorf("%w: the hashes do not end where the signature starts", ErrBadSigned)
	}
	page := limit
	if log := directory[pageSizeOffset]; log != 0 {
		if log > 30 {
			return ErrBadSigned
		}
		page = 1 << log
	}
	if page == 0 || slots != (limit+page-1)/page || hashAt > uint64(len(directory)) || slots*sha256Size > uint64(len(directory))-hashAt {
		return ErrBadSigned
	}
	for i := range slots {
		end := min((i+1)*page, limit)
		sum := sha256.Sum256(data[i*page : end])
		if !bytes.Equal(sum[:], directory[hashAt+i*sha256Size:hashAt+(i+1)*sha256Size]) {
			return ErrHashes
		}
	}
	return nil
}

func checkDirectory(directory []byte) error {
	if binary.BigEndian.Uint32(directory[12:])&runtimeFlag == 0 {
		return ErrNoRuntime
	}
	at := uint64(binary.BigEndian.Uint32(directory[20:]))
	if at >= uint64(len(directory)) {
		return ErrBadSigned
	}
	name, _, closed := bytes.Cut(directory[at:], []byte{0})
	if !closed {
		return ErrBadSigned
	}
	if string(name) != Identifier {
		return ErrIdentifier
	}
	return nil
}
