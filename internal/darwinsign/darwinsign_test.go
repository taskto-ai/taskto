package darwinsign

import (
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"math"
	"testing"
)

func u32(n int) uint32 { return uint32(n & math.MaxUint32) }

type program struct {
	cpu        uint32
	fileType   uint32
	flags      uint32
	identifier string
	body       []byte
	entitle    []byte
	hashType   byte
	noSign     bool
	shortBy    int
}

const (
	headerSize = 32
	commandLen = 16
	pageLog    = 12
	pageSize   = 1 << pageLog
)

func good() program {
	body := make([]byte, 3*pageSize/2)
	for i := range body {
		body[i] = byte(i * 7)
	}
	return program{cpu: 0x0100000c, fileType: 2, flags: 0x10002, identifier: Identifier, body: body, hashType: hashTypeSHA256}
}

func (p program) build() []byte {
	data := make([]byte, headerSize+commandLen)
	le := binary.LittleEndian
	le.PutUint32(data[0:], 0xfeedfacf)
	le.PutUint32(data[4:], p.cpu)
	le.PutUint32(data[12:], p.fileType)
	if !p.noSign {
		le.PutUint32(data[16:], 1)
		le.PutUint32(data[20:], commandLen)
		le.PutUint32(data[headerSize:], loadCodeSignature)
		le.PutUint32(data[headerSize+4:], commandLen)
	}
	data = append(data, p.body...)
	if p.noSign {
		return data
	}
	signatureAt := len(data)
	be := binary.BigEndian
	identAt := 44
	hashAt := identAt + len(p.identifier) + 1
	slots := (signatureAt + pageSize - 1) / pageSize
	directory := make([]byte, hashAt+slots*sha256.Size)
	be.PutUint32(directory[0:], codeDirectoryMagic)
	be.PutUint32(directory[4:], u32(len(directory)))
	be.PutUint32(directory[8:], 0x20400)
	be.PutUint32(directory[12:], p.flags)
	be.PutUint32(directory[16:], u32(hashAt))
	be.PutUint32(directory[20:], u32(identAt))
	be.PutUint32(directory[28:], u32(slots))
	be.PutUint32(directory[32:], u32(signatureAt-p.shortBy))
	directory[36] = sha256.Size
	directory[37] = p.hashType
	directory[39] = pageLog
	copy(directory[identAt:], p.identifier)
	blobs := [][]byte{directory}
	if p.entitle != nil {
		blobs = append(blobs, p.entitle)
	}
	signature := make([]byte, 12+8*len(blobs))
	be.PutUint32(signature[0:], superBlobMagic)
	be.PutUint32(signature[8:], u32(len(blobs)))
	directoryAt := len(signature)
	for i, blob := range blobs {
		slot := uint32(codeDirectorySlot)
		if i > 0 {
			slot = 5
		}
		be.PutUint32(signature[12+8*i:], slot)
		be.PutUint32(signature[16+8*i:], u32(len(signature)))
		signature = append(signature, blob...)
	}
	be.PutUint32(signature[4:], u32(len(signature)))
	le.PutUint32(data[headerSize+8:], u32(signatureAt))
	le.PutUint32(data[headerSize+12:], u32(len(signature)))
	for i := range slots {
		sum := sha256.Sum256(data[i*pageSize : min((i+1)*pageSize, signatureAt)])
		copy(signature[directoryAt+hashAt+i*sha256.Size:], sum[:])
	}
	return append(data, signature...)
}

func TestASignedHardenedProgramOfTheNodeIsAccepted(t *testing.T) {
	t.Parallel()
	data := good().build()
	if err := Verify(data, Digest(data)); err != nil {
		t.Fatal(err)
	}
}

func TestVerifyRefusesWhatTheSigningJobDidNotMakeAndSign(t *testing.T) {
	t.Parallel()
	notARM := good()
	notARM.cpu = 7
	notExec := good()
	notExec.fileType = 6
	noRuntime := good()
	noRuntime.flags = 0x2
	renamed := good()
	renamed.identifier = "taskto-1234"
	sha1 := good()
	sha1.hashType = 1
	debuggable := good()
	debuggable.entitle = append([]byte{0xfa, 0xde, 0x71, 0x71, 0, 0, 0, 0}, []byte("<key>com.apple.security.get-task-allow</key>")...)
	ciTag := good()
	ciTag.body = append(ciTag.body, []byte("build -tags=nospeechlib,taskto_ci_sip")...)
	ciFake := good()
	ciFake.body = append(ciFake.body, []byte("/Library/taskto-ci-csrutil/csrutil")...)
	short := good()
	short.shortBy = 1
	unsigned := good()
	unsigned.noSign = true
	for name, tc := range map[string]struct {
		program program
		want    error
	}{
		"a program with no signature":             {unsigned, ErrUnsigned},
		"another cpu":                             {notARM, ErrNotARM64},
		"a library":                               {notExec, ErrNotARM64},
		"no hardened runtime":                     {noRuntime, ErrNoRuntime},
		"another identifier":                      {renamed, ErrIdentifier},
		"hashes that stop short of the signature": {short, ErrBadSigned},
		"hashes that are not SHA-256":             {sha1, ErrBadSigned},
		"get-task-allow":                          {debuggable, ErrDebuggable},
		"the CI build's tag":                      {ciTag, ErrCIBuild},
		"the CI build's fake csrutil":             {ciFake, ErrCIBuild},
	} {
		data := tc.program.build()
		if err := Verify(data, Digest(data)); !errors.Is(err, tc.want) {
			t.Errorf("%s: %v, want %v", name, err, tc.want)
		}
	}
}

func TestVerifyRefusesARegularFileThatIsNotAProgram(t *testing.T) {
	t.Parallel()
	for name, data := range map[string][]byte{"text": []byte("program"), "empty": {}, "a script": []byte("#!/bin/sh\nexit 0\n")} {
		if err := Verify(data, Digest(data)); !errors.Is(err, ErrNotMachO) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestVerifyRefusesBytesThatChangedAfterTheSigningJobHashedThem(t *testing.T) {
	t.Parallel()
	data := good().build()
	digest := Digest(data)
	data[headerSize+commandLen+100] ^= 0xff
	if err := Verify(data, digest); !errors.Is(err, ErrDigest) {
		t.Errorf("a changed program with the old digest: %v", err)
	}
	if err := Verify(data, Digest(data)); !errors.Is(err, ErrHashes) {
		t.Errorf("a changed program whose digest was recomputed: %v", err)
	}
	if err := Verify(data, ""); !errors.Is(err, ErrDigest) {
		t.Errorf("no digest given: %v", err)
	}
}

func TestVerifyRefusesASignatureThatIsCutOrPointsOutsideTheFile(t *testing.T) {
	t.Parallel()
	data := good().build()
	for _, cut := range []int{len(data) - 1, len(data) - 40, headerSize + commandLen + 10} {
		short := data[:cut]
		if err := Verify(short, Digest(short)); err == nil {
			t.Errorf("a program cut to %d bytes was accepted", cut)
		}
	}
	outside := good().build()
	binary.LittleEndian.PutUint32(outside[headerSize+8:], u32(len(outside)+100))
	if err := Verify(outside, Digest(outside)); !errors.Is(err, ErrBadSigned) {
		t.Errorf("a signature outside the file: %v", err)
	}
}
